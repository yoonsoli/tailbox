// Package server is the drive server behind `tailbox serve` and share mode:
// the wire protocol in docs/DESIGN.md "Drive server wire protocol" over one folder.
package server

import (
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	mrand "math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"tailbox/internal/tree"
	"tailbox/webdist"
)

type Config struct {
	Root     string
	Token    string   // bearer token; "" accepts no bearer
	Identity bool     // share mode: trust Tailscale-User-Login on loopback requests
	Allow    []string // logins allowed in share mode; "*" allows any tailnet user
	ReadOnly bool     // browse only (folder picker, ls, get): no id required, nothing written
	Version  string
	Name     string // display name; default hostname
	// Settle hides files modified within this window from /tree (still being
	// written). serve and share use 2 s; tests use 0.
	Settle   time.Duration
	Password PasswordHash // public link: login with this password, then a session cookie. "" = off
	Prefix   string       // path this server is mounted under on its public URL ("" or "/tailbox")
}

type Server struct {
	cfg  Config
	abs  string
	root *os.Root
	mux  *http.ServeMux
	ui   http.Handler

	mu   sync.Mutex // in-process half of the check-and-change lock; flock on lockf is the cross-process half
	lock *os.File

	scanMu sync.Mutex
	gen    atomic.Int64 // bumped by every change this server makes; a cached scan from an older gen is stale
	last   *scanResult
	walk   time.Duration

	sessions sessions
	limit    limiter
}

type scanResult struct {
	at      time.Time
	gen     int64
	etag    string
	entries []tree.Entry
	opaque  []string
}

const (
	maxSpeedtest = 256 << 20
	trashDir     = ".tailbox/trash"
)

func New(cfg Config) (*Server, error) {
	abs, err := filepath.Abs(cfg.Root)
	if err != nil {
		return nil, err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return nil, err
	}
	if st, err := os.Stat(abs); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", abs)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	if cfg.Name == "" {
		cfg.Name, _ = os.Hostname()
	}
	s := &Server{cfg: cfg, abs: abs, root: root, mux: http.NewServeMux(), ui: webdist.Handler(cfg.Prefix)}
	for pattern, h := range map[string]http.HandlerFunc{
		"GET /api/whoami":       s.whoami,
		"GET /api/v1/ping":      s.ping,
		"GET /api/v1/tree":      s.tree,
		"GET /api/v1/wait":      s.wait,
		"GET /api/v1/list":      s.list,
		"GET /api/v1/file":      s.getFile,
		"PUT /api/v1/file":      s.putFile,
		"GET /api/v1/hash":      s.hash,
		"POST /api/v1/mkdir":    s.mkdir,
		"POST /api/v1/delete":   s.delete,
		"POST /api/v1/move":     s.move,
		"GET /api/v1/speedtest": s.speedDown,
		"PUT /api/v1/speedtest": s.speedUp,
		"/api/":                 func(w http.ResponseWriter, r *http.Request) { fail(w, errNoRoute) },
	} {
		s.mux.HandleFunc(pattern, h)
	}
	if cfg.Password != "" {
		s.mux.HandleFunc("POST /api/login", s.login)
		s.mux.HandleFunc("POST /api/logout", s.logout)
	}
	if id, _ := s.identity(); id != "" && !cfg.ReadOnly {
		go s.cleanTbparts()
	}
	return s, nil
}

func (s *Server) Close() error {
	if s.lock != nil {
		s.lock.Close()
	}
	return s.root.Close()
}

// Root is the absolute folder being served.
func (s *Server) Root() string { return s.abs }

var (
	errUnauthorized   = errors.New("unauthorized")
	errCrossOrigin    = errors.New("cross-origin request refused")
	errNotInitialized = errors.New("this folder is not set up for TailBox yet (.tailbox/id missing)")
	errRootChanged    = errors.New("the served folder was replaced or unmounted while the server ran")
	errReadOnly       = errors.New("this server is read-only")
	errNoRoute        = errors.New("no such endpoint")
	errExists         = errors.New("something is already at that path")
	errNotEmpty       = errors.New("folder is not empty")
	errNotFolder      = errors.New("not a folder")
	errIsFolder       = errors.New("is a folder")
	errOpaque         = errors.New("symlinks and special files are not synced")
	errSize           = errors.New("body size does not match size=")
	errBadParam       = errors.New("bad or missing parameter")
)

type precondError struct{ current *tree.Entry }

func (precondError) Error() string { return "remote changed since it was listed" }

var errTable = []struct {
	err    error
	status int
	code   string
}{
	{errUnauthorized, 401, "unauthorized"},
	{errWrongPassword, 401, "wrong_password"},
	{errTooMany, 429, "too_many_attempts"},
	{errCrossOrigin, 403, "forbidden"},
	{errReadOnly, 403, "read_only"},
	{fs.ErrPermission, 403, "forbidden"},
	{errNotInitialized, 409, "not_initialized"},
	{errRootChanged, 503, "root_changed"},
	{errNoRoute, 404, "not_found"},
	{fs.ErrNotExist, 404, "not_found"},
	{errExists, 409, "exists"},
	{fs.ErrExist, 409, "exists"},
	{syscall.ENOTDIR, 409, "exists"},
	{errNotEmpty, 409, "not_empty"},
	{syscall.ENOTEMPTY, 409, "not_empty"},
	{errOpaque, 409, "opaque"},
	{errNotFolder, 400, "not_a_folder"},
	{errIsFolder, 400, "is_a_folder"},
	{errSize, 400, "size_mismatch"},
	{errBadParam, 400, "bad_request"},
	{tree.ErrBadPath, 400, "bad_path"},
	{syscall.EINVAL, 400, "bad_path"},
	{syscall.ENAMETOOLONG, 400, "bad_path"},
}

func fail(w http.ResponseWriter, err error) {
	var pe precondError
	if errors.As(err, &pe) {
		reply(w, 409, map[string]any{"error": pe.Error(), "code": "precondition", "current": pe.current})
		return
	}
	status, code := 500, "internal"
	for _, t := range errTable {
		if errors.Is(err, t.err) {
			status, code = t.status, t.code
			break
		}
	}
	if status == 500 && strings.Contains(err.Error(), "path escapes") {
		status, code = 400, "bad_path" // os.Root refused a symlink pointing outside the root
	}
	reply(w, status, map[string]string{"error": err.Error(), "code": code})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func replyGzip(w http.ResponseWriter, r *http.Request, v any) {
	if !acceptsGzip(r) {
		reply(w, 200, v)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Vary", "Accept-Encoding")
	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
	json.NewEncoder(gz).Encode(v)
	gz.Close()
}

func acceptsGzip(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
}

type userKey struct{}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-TailBox", s.cfg.Version)
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		s.ui.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/api/whoami", "/api/login", "/api/logout":
		if s.cfg.Password != "" {
			s.mux.ServeHTTP(w, r) // they read the session cookie themselves
			return
		}
	}
	user, err := s.authorize(r)
	if err != nil {
		fail(w, err)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), userKey{}, user))
	if strings.HasPrefix(r.URL.Path, "/api/v1/") {
		initCall := r.URL.Path == "/api/v1/ping" && r.URL.Query().Get("init") == "1"
		if id, err := s.identity(); err != nil {
			fail(w, err)
			return
		} else if id == "" && !initCall && !s.cfg.ReadOnly {
			fail(w, errNotInitialized)
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) authorize(r *http.Request) (user string, err error) {
	if tok := s.cfg.Token; tok != "" {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+tok)) == 1 {
			return "", nil
		}
	}
	if s.cfg.Identity && fromLoopback(r) {
		login := r.Header.Get("Tailscale-User-Login")
		if login != "" && s.allowed(login) {
			// The identity header is ambient authority, like a cookie: a page on
			// another origin must not be able to make the browser write here.
			if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
				return "", errCrossOrigin
			}
			return login, nil
		}
	}
	if s.cfg.Password != "" && s.loggedIn(r) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
			return "", errCrossOrigin
		}
		return "", nil
	}
	return "", errUnauthorized
}

func (s *Server) allowed(login string) bool {
	for _, a := range s.cfg.Allow {
		if a == "*" || strings.EqualFold(a, login) {
			return true
		}
	}
	return false
}

func fromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	return u.Host == r.Host || u.Host == r.Header.Get("X-Forwarded-Host")
}

// identity is "<id>:<root inode>", or "" when .tailbox/id does not exist. It
// fails when the path no longer names the folder this server opened (an
// unmount or a replaced folder), because then scans and file operations would
// disagree about which folder they see.
func (s *Server) identity() (string, error) {
	fdSt, err := s.root.Stat(".")
	if err != nil {
		return "", errRootChanged
	}
	if pathSt, err := os.Stat(s.abs); err != nil || !os.SameFile(fdSt, pathSt) {
		return "", errRootChanged
	}
	b, err := s.root.ReadFile(".tailbox/id")
	if errors.Is(err, fs.ErrNotExist) || (err == nil && strings.TrimSpace(string(b)) == "") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)) + ":" + strconv.FormatUint(inode(fdSt), 10), nil
}

// Init creates .tailbox/id if it is missing. Two servers racing agree on one id:
// the id is written in full to a temp file and published with link(), which
// fails if another server published first.
func (s *Server) Init() error {
	if s.cfg.ReadOnly {
		return errReadOnly
	}
	if err := s.root.MkdirAll(".tailbox", 0o755); err != nil {
		return err
	}
	if _, err := s.root.Stat(".tailbox/id"); err == nil {
		return nil
	}
	tmp := ".tailbox/id." + randHex(4) + ".tmp"
	if err := s.root.WriteFile(tmp, []byte(randHex(12)+"\n"), 0o644); err != nil {
		return err
	}
	defer s.root.Remove(tmp)
	if f, err := s.root.Open(tmp); err == nil {
		f.Sync()
		f.Close()
	}
	err := s.root.Link(tmp, ".tailbox/id")
	if err != nil && !errors.Is(err, fs.ErrExist) {
		// No hard links on this filesystem (exFAT, some FUSE): exclusive create instead.
		f, cerr := s.root.OpenFile(".tailbox/id", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(cerr, fs.ErrExist) {
			return nil
		}
		if cerr != nil {
			return cerr
		}
		b, _ := s.root.ReadFile(tmp)
		f.Write(b)
		f.Sync()
		f.Close()
	}
	s.syncDir(".tailbox")
	s.gen.Add(1)
	return nil
}

// locked runs a check-and-change under the in-process mutex and flock on
// .tailbox/lock, so two helpers on one folder cannot both pass a precondition.
func (s *Server) locked(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		f, err := s.root.OpenFile(".tailbox/lock", os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return err
		}
		s.lock = f
	}
	// ponytail: a filesystem without flock (some FUSE mounts) falls back to the
	// in-process mutex only; two helpers on such a folder could then race.
	if err := syscall.Flock(int(s.lock.Fd()), syscall.LOCK_EX); err == nil {
		defer syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
	}
	err := fn()
	s.gen.Add(1)
	return err
}

func param(r *http.Request, name string) (string, error) {
	return tree.Clean(r.URL.Query().Get(name))
}

// disk maps an NFC key to its relative on-disk path. Each existing component
// resolves to its real spelling (an NFD name copied from a Mac); components
// that do not exist yet keep the NFC spelling.
func (s *Server) disk(key string) (string, error) {
	if key == "" {
		return ".", nil
	}
	cur := ""
	segs := strings.Split(key, "/")
	for i, seg := range segs {
		name, err := s.child(cur, seg)
		if err != nil {
			return "", err
		}
		if name == "" {
			return path.Join(append([]string{cur}, segs[i:]...)...), nil
		}
		cur = path.Join(cur, name)
	}
	return cur, nil
}

func (s *Server) child(dir, nfc string) (string, error) {
	_, err := s.root.Lstat(path.Join(dir, nfc))
	if err == nil {
		return nfc, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	f, err := s.root.Open(dotIfEmpty(dir))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	names, _ := f.Readdirnames(-1)
	for _, n := range names {
		if norm.NFC.String(n) == nfc {
			return n, nil
		}
	}
	return "", nil
}

func dotIfEmpty(p string) string {
	if p == "" {
		return "."
	}
	return p
}

func (s *Server) stat(key, disk string) (*tree.Entry, fs.FileInfo, error) {
	fi, err := s.root.Lstat(disk)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	switch {
	case fi.Mode().IsRegular():
		return &tree.Entry{Path: key, Kind: tree.File, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Ino: inode(fi)}, fi, nil
	case fi.IsDir():
		return &tree.Entry{Path: key, Kind: tree.Dir, Ino: inode(fi)}, fi, nil
	}
	return nil, nil, errOpaque
}

func inode(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

func (s *Server) matches(cond string, cur *tree.Entry, disk string) bool {
	if cond == "emptydir" {
		return cur != nil && cur.Kind == tree.Dir && s.emptyDir(disk)
	}
	return tree.Matches(cond, cur)
}

func (s *Server) emptyDir(disk string) bool {
	f, err := s.root.Open(disk)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return false
	}
	for _, n := range names {
		if !tree.Ignored(n) {
			return false
		}
	}
	return true
}

func (s *Server) syncDir(disk string) {
	if f, err := s.root.Open(dotIfEmpty(disk)); err == nil {
		f.Sync()
		f.Close()
	}
}

func (s *Server) trashPath(disk string, isDir bool) (string, error) {
	base := path.Join(trashDir, time.Now().Format("2006-01-02"), disk)
	if err := s.root.MkdirAll(path.Dir(base), 0o755); err != nil {
		return "", err
	}
	ext := ""
	if !isDir {
		ext = path.Ext(base)
	}
	stem := strings.TrimSuffix(base, ext)
	p := base
	for i := 2; ; i++ {
		if _, err := s.root.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
		p = fmt.Sprintf("%s (%d)%s", stem, i, ext)
	}
}

func (s *Server) scan(forWait bool) (*scanResult, error) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	maxAge := time.Second
	if forWait {
		maxAge = max(time.Second, 10*s.walk)
	}
	g := s.gen.Load()
	if c := s.last; c != nil && c.gen == g && time.Since(c.at) < maxAge {
		return c, nil
	}
	start := time.Now()
	snap, err := tree.Scan(s.abs)
	if err != nil {
		return nil, err
	}
	s.walk = time.Since(start)
	if s.cfg.Settle > 0 {
		settleOpaque(snap, start, s.cfg.Settle)
	}
	sort.Strings(snap.Opaque)
	etag := snap.Entries.ETag()
	if len(snap.Opaque) > 0 {
		h := sha256.Sum256([]byte(etag + "\x00" + strings.Join(snap.Opaque, "\x00")))
		etag = hex.EncodeToString(h[:])[:20]
	}
	s.last = &scanResult{at: start, gen: g, etag: etag, entries: snap.Entries.Sorted(), opaque: snap.Opaque}
	if s.last.opaque == nil {
		s.last.opaque = []string{}
	}
	return s.last, nil
}

// settleOpaque hides files modified within d (a lab job still writing them)
// so clients never download half a file; the etag changes once they settle,
// which wakes /wait. Future mtimes are not "being written".
func settleOpaque(snap *tree.Snapshot, now time.Time, d time.Duration) {
	lo, hi := now.Add(-d).UnixNano(), now.Add(time.Second).UnixNano()
	for p, e := range snap.Entries {
		if e.Kind == tree.File && e.Mtime > lo && e.Mtime <= hi {
			delete(snap.Entries, p)
			snap.Opaque = append(snap.Opaque, p)
		}
	}
}

func (s *Server) tree(w http.ResponseWriter, r *http.Request) {
	sc, err := s.scan(false)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("ETag", `"`+sc.etag+`"`)
	if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Trim(strings.TrimPrefix(inm, "W/"), `"`) == sc.etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	replyGzip(w, r, map[string]any{"etag": sc.etag, "entries": sc.entries, "opaque": sc.opaque})
}

func (s *Server) wait(w http.ResponseWriter, r *http.Request) {
	etag := r.URL.Query().Get("etag")
	secs, _ := strconv.Atoi(r.URL.Query().Get("timeout"))
	if secs <= 0 || secs > 60 {
		secs = 25
	}
	deadline := time.NewTimer(time.Duration(secs) * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		sc, err := s.scan(true)
		if err != nil {
			fail(w, err)
			return
		}
		if sc.etag != etag {
			reply(w, 200, map[string]string{"etag": sc.etag})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-tick.C:
		}
	}
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Password != "" && !s.loggedIn(r) {
		reply(w, 200, map[string]string{"mode": "login", "name": s.cfg.Name})
		return
	}
	reply(w, 200, map[string]any{
		"mode": "files", "name": s.cfg.Name, "user": userOf(r),
		"readOnly": s.cfg.ReadOnly, "canLogout": s.cfg.Password != "",
	})
}

func userOf(r *http.Request) string {
	u, _ := r.Context().Value(userKey{}).(string)
	return u
}

func (s *Server) ping(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("init") == "1" {
		if err := s.Init(); err != nil {
			fail(w, err)
			return
		}
	}
	id, err := s.identity()
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, map[string]string{
		"app": "tailbox", "version": s.cfg.Version, "rootId": id, "name": s.cfg.Name,
		"os": runtime.GOOS, "arch": runtime.GOARCH, "user": userOf(r),
	})
}

type listEntry struct {
	Name  string    `json:"name"`
	Kind  tree.Kind `json:"t"`
	Size  int64     `json:"s,omitempty"`
	Mtime int64     `json:"m,omitempty"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	key, err := param(r, "path")
	if err != nil {
		fail(w, err)
		return
	}
	disk, err := s.disk(key)
	if err != nil {
		fail(w, err)
		return
	}
	f, err := s.root.Open(disk)
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.IsDir() {
		fail(w, errNotFolder)
		return
	}
	des, err := f.ReadDir(-1)
	if err != nil {
		fail(w, err)
		return
	}
	out := []listEntry{}
	for _, de := range des {
		t := de.Type()
		if tree.Ignored(de.Name()) || !(t.IsDir() || t.IsRegular()) {
			continue
		}
		e := listEntry{Name: norm.NFC.String(de.Name()), Kind: tree.Dir}
		if t.IsRegular() {
			info, err := de.Info()
			if err != nil {
				continue
			}
			e.Kind, e.Size, e.Mtime = tree.File, info.Size(), info.ModTime().UnixNano()
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == tree.Dir
		}
		a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name)
		if a != b {
			return a < b
		}
		return out[i].Name < out[j].Name
	})
	reply(w, 200, map[string]any{"path": key, "entries": out})
}

func (s *Server) openFile(r *http.Request) (*os.File, fs.FileInfo, string, error) {
	key, err := param(r, "path")
	if err != nil {
		return nil, nil, "", err
	}
	if key == "" {
		return nil, nil, "", errIsFolder
	}
	disk, err := s.disk(key)
	if err != nil {
		return nil, nil, "", err
	}
	f, err := s.root.Open(disk)
	if err != nil {
		return nil, nil, "", err
	}
	st, err := f.Stat()
	if err == nil && !st.Mode().IsRegular() {
		err = errIsFolder
	}
	if err != nil {
		f.Close()
		return nil, nil, "", err
	}
	return f, st, key, nil
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	f, st, key, err := s.openFile(r)
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("X-Mtime", strconv.FormatInt(st.ModTime().UnixNano(), 10))
	h.Set("X-Size", strconv.FormatInt(st.Size(), 10))
	name := path.Base(key)
	if r.URL.Query().Get("dl") == "1" {
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	}
	if r.Header.Get("Range") == "" && acceptsGzip(r) {
		if sample, ok := compressible(f); ok {
			ct := mime.TypeByExtension(path.Ext(name))
			if ct == "" {
				ct = http.DetectContentType(sample)
			}
			h.Set("Content-Type", ct)
			h.Set("Content-Encoding", "gzip")
			h.Set("Vary", "Accept-Encoding")
			if r.Method == http.MethodHead {
				return
			}
			gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
			io.Copy(gz, f)
			gz.Close()
			return
		}
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

// compressible applies the protocol's rule: gzip when the first 64 KiB shrink
// below 90% at zlib level 1. It returns the sample for content sniffing.
func compressible(f *os.File) ([]byte, bool) {
	buf := make([]byte, 64<<10)
	n, _ := f.ReadAt(buf, 0)
	if n == 0 {
		return nil, false
	}
	var c counter
	zw, _ := zlib.NewWriterLevel(&c, 1)
	zw.Write(buf[:n])
	zw.Close()
	return buf[:n], c.n < int64(n)*9/10
}

type counter struct{ n int64 }

func (c *counter) Write(p []byte) (int, error) { c.n += int64(len(p)); return len(p), nil }

func (s *Server) hash(w http.ResponseWriter, r *http.Request) {
	f, _, _, err := s.openFile(r)
	if err != nil {
		fail(w, err)
		return
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, map[string]string{"sha256": hex.EncodeToString(h.Sum(nil))})
}

func (s *Server) putFile(w http.ResponseWriter, r *http.Request) {
	e, err := s.upload(r)
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, e)
}

func (s *Server) upload(r *http.Request) (tree.Entry, error) {
	var out tree.Entry
	if s.cfg.ReadOnly {
		return out, errReadOnly
	}
	q := r.URL.Query()
	key, err := param(r, "path")
	if err != nil {
		return out, err
	}
	mtime, err1 := strconv.ParseInt(q.Get("mtime"), 10, 64)
	size, err2 := strconv.ParseInt(q.Get("size"), 10, 64)
	if q.Get("size") == "" && r.ContentLength >= 0 && r.Header.Get("Content-Encoding") == "" {
		size, err2 = r.ContentLength, nil // the web UI's XHR upload: Content-Length is the declared size
	}
	if key == "" || err1 != nil || err2 != nil || size < 0 {
		return out, errBadParam
	}
	cond := q.Get("if")
	parentKey, name := path.Split(key)
	parent, err := s.disk(strings.TrimSuffix(parentKey, "/"))
	if err != nil {
		return out, err
	}
	if err := s.root.MkdirAll(parent, 0o755); err != nil {
		return out, err
	}
	tmp := path.Join(parent, "."+truncate(name, 180)+"."+tmpStamp()+".tbpart")
	f, err := s.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return out, err
	}
	committed := false
	defer func() {
		if !committed {
			f.Close()
			s.root.Remove(tmp)
		}
	}()
	var body io.Reader = r.Body
	if r.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return out, errBadParam
		}
		body = gz
	}
	n, err := io.Copy(f, io.LimitReader(body, size+1))
	if err != nil {
		return out, err
	}
	if n != size {
		return out, errSize
	}
	if err := f.Sync(); err != nil {
		return out, err
	}
	if err := f.Close(); err != nil {
		return out, err
	}
	mt := time.Unix(0, mtime/1000*1000)
	if err := s.root.Chtimes(tmp, mt, mt); err != nil {
		return out, err
	}
	s.syncDir(parent)
	err = s.locked(func() error {
		real, err := s.child(parent, name)
		if err != nil {
			return err
		}
		if real == "" {
			real = name
		}
		disk := path.Join(parent, real)
		cur, fi, err := s.stat(key, disk)
		if err != nil {
			return err
		}
		if !s.matches(cond, cur, disk) {
			return precondError{cur}
		}
		switch {
		case cur == nil:
			// link refuses to replace, so a file that appeared meanwhile (written by
			// something other than a TailBox server) is never clobbered.
			if err := s.root.Link(tmp, disk); errors.Is(err, fs.ErrExist) {
				now, _, _ := s.stat(key, disk)
				return precondError{now}
			} else if err == nil {
				s.root.Remove(tmp)
			} else if err := s.root.Rename(tmp, disk); err != nil {
				return err
			}
		case cur.Kind == tree.Dir:
			return errIsFolder
		default:
			s.root.Chmod(tmp, fi.Mode().Perm())
			if dst, err := s.trashPath(disk, false); err == nil {
				if s.root.Link(disk, dst) != nil {
					s.root.Rename(disk, dst)
				}
			}
			if err := s.root.Rename(tmp, disk); err != nil {
				return err
			}
		}
		committed = true
		s.syncDir(parent)
		e, _, err := s.stat(key, disk)
		if err == nil && e != nil {
			out = *e
		}
		return err
	})
	return out, err
}

// tmpStamp names in-flight uploads so the 24 h cleanup can age them by name:
// their mtime is set to the client's (possibly old) mtime before the commit.
func tmpStamp() string {
	return strconv.FormatInt(time.Now().Unix(), 36) + "-" + randHex(4)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func (s *Server) cleanTbparts() {
	cutoff := time.Now().Add(-24 * time.Hour).Unix()
	filepath.WalkDir(s.abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() && name == ".tailbox" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(name, ".tbpart") {
			return nil
		}
		stamp := strings.TrimSuffix(name, ".tbpart")
		stamp = stamp[strings.LastIndexByte(stamp, '.')+1:]
		ts, _, ok := strings.Cut(stamp, "-")
		if t, err := strconv.ParseInt(ts, 36, 64); ok && err == nil && t < cutoff {
			if rel, err := filepath.Rel(s.abs, p); err == nil {
				s.root.Remove(rel)
			}
		}
		return nil
	})
}

func (s *Server) mkdir(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ReadOnly {
		fail(w, errReadOnly)
		return
	}
	key, err := param(r, "path")
	if err != nil {
		fail(w, err)
		return
	}
	err = s.locked(func() error {
		disk, err := s.disk(key)
		if err != nil {
			return err
		}
		cur, _, err := s.stat(key, disk)
		if err != nil {
			return err
		}
		if cur != nil && cur.Kind == tree.File {
			return errExists
		}
		return s.root.MkdirAll(disk, 0o755)
	})
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, tree.Entry{Path: key, Kind: tree.Dir})
}

func (s *Server) delete(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ReadOnly {
		fail(w, errReadOnly)
		return
	}
	key, err := param(r, "path")
	if err != nil || key == "" {
		fail(w, cmpErr(err, tree.ErrBadPath))
		return
	}
	cond := r.URL.Query().Get("if")
	err = s.locked(func() error {
		disk, err := s.disk(key)
		if err != nil {
			return err
		}
		cur, _, err := s.stat(key, disk)
		if err != nil || cur == nil {
			return err
		}
		if !s.matches(cond, cur, disk) {
			return precondError{cur}
		}
		// recursive=1 is for people deleting a folder in the web UI; the whole
		// folder goes to trash. Sync never sends it.
		if cur.Kind == tree.Dir && r.URL.Query().Get("recursive") != "1" && !s.emptyDir(disk) {
			return errNotEmpty
		}
		dst, err := s.trashPath(disk, cur.Kind == tree.Dir)
		if err != nil {
			return err
		}
		if err := s.root.Rename(disk, dst); err != nil {
			return err
		}
		s.syncDir(path.Dir(disk))
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, map[string]bool{"ok": true})
}

func cmpErr(err, fallback error) error {
	if err != nil {
		return err
	}
	return fallback
}

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	if s.cfg.ReadOnly {
		fail(w, errReadOnly)
		return
	}
	from, err1 := param(r, "from")
	to, err2 := param(r, "to")
	if err := errors.Join(err1, err2); err != nil || from == "" || to == "" || from == to {
		fail(w, cmpErr(err, tree.ErrBadPath))
		return
	}
	cond := r.URL.Query().Get("if")
	err := s.locked(func() error {
		src, err := s.disk(from)
		if err != nil {
			return err
		}
		cur, srcInfo, err := s.stat(from, src)
		if err != nil {
			return err
		}
		if cur == nil && cond == "" {
			return fs.ErrNotExist
		}
		if !s.matches(cond, cur, src) {
			return precondError{cur}
		}
		parentKey, name := path.Split(to)
		parent, err := s.disk(strings.TrimSuffix(parentKey, "/"))
		if err != nil {
			return err
		}
		real, err := s.child(parent, name)
		if err != nil {
			return err
		}
		dst := path.Join(parent, name)
		if real != "" {
			// Only a case- or normalization-only rename may land on an existing name.
			if fi, err := s.root.Lstat(path.Join(parent, real)); err != nil || !os.SameFile(fi, srcInfo) {
				return errExists
			}
		}
		if err := s.root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
		if err := s.root.Rename(src, dst); err != nil {
			return err
		}
		s.syncDir(parent)
		return nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, map[string]bool{"ok": true})
}

func (s *Server) speedDown(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseInt(r.URL.Query().Get("bytes"), 10, 64)
	if err != nil || n < 0 || n > maxSpeedtest {
		fail(w, errBadParam)
		return
	}
	var seed [32]byte
	rand.Read(seed[:])
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(n, 10))
	io.Copy(w, io.LimitReader(mrand.NewChaCha8(seed), n))
}

func (s *Server) speedUp(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	n, err := io.Copy(io.Discard, r.Body)
	if err != nil {
		fail(w, err)
		return
	}
	reply(w, 200, map[string]int64{"bytes": n, "ms": time.Since(start).Milliseconds()})
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
