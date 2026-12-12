// Package engine is `tailbox app`: the control API the Mac app's console UI
// talks to (docs/DESIGN.md "Engine control API"). It owns the config, one
// syncer per drive, and share mode.
package engine

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"tailbox/internal/platform"
	"tailbox/internal/remote"
	"tailbox/internal/server"
	"tailbox/internal/syncer"
	"tailbox/internal/tailscale"
	"tailbox/webdist"
)

type Options struct {
	Listen    string // "127.0.0.1:0"
	ConfigDir string // "" = the platform default (DefaultConfigDir)
	HelperDir string // helpers for SSH hosts; "" = next to the executable
	Version   string
	Stdin     io.Reader // the engine exits when it reaches EOF
	Ready     io.Writer // receives the one TAILBOX_READY line
}

// DefaultConfigDir is ~/Library/Application Support/TailBox on macOS,
// %AppData%\TailBox on Windows, and ~/.config/tailbox elsewhere.
// TAILBOX_CONFIG_DIR overrides it.
func DefaultConfigDir() string {
	if d := os.Getenv("TAILBOX_CONFIG_DIR"); d != "" {
		return d
	}
	base, err := os.UserConfigDir()
	if err != nil {
		base = filepath.Join(os.Getenv("HOME"), ".config")
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return filepath.Join(base, "TailBox")
	}
	return filepath.Join(base, "tailbox")
}

type Config struct {
	Drives []DriveConfig `json:"drives"`
	Share  ShareConfig   `json:"share"`
}

type DriveConfig struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Local  string      `json:"local"`
	Remote remote.Spec `json:"remote"`
	Paused bool        `json:"paused,omitempty"`
}

type ShareConfig struct {
	Enabled    bool         `json:"enabled"`
	Folder     string       `json:"folder"`
	Port       int          `json:"port"`
	AllowUsers []string     `json:"allowUsers"`
	Public     PublicConfig `json:"public"`
}

// PublicConfig is the share's public link: read-only, behind a password,
// through Funnel. It is on only while the share is.
type PublicConfig struct {
	Enabled      bool                `json:"enabled"`
	PasswordHash server.PasswordHash `json:"passwordHash,omitempty"`
}

func loadConfig(dir string) (Config, error) {
	var c Config
	b, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return Config{Share: ShareConfig{Port: 10443}}, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	return c, err
}

func writeFileAtomic(p string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + "." + randHex(4) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

type Engine struct {
	opt    Options
	dir    string
	token  string
	origin string
	log    *logRing
	ctx    context.Context
	mux    *http.ServeMux
	ui     http.Handler

	mu       sync.Mutex // guards cfg, drives, share, shareErr
	cfg      Config
	drives   map[string]*drive
	share    *Share
	shareErr string

	browse browser
	ts     tsCache
}

type drive struct {
	DriveConfig
	s      *syncer.Syncer
	cancel context.CancelFunc
	done   chan struct{}
}

// Run serves the control API until ctx ends or opt.Stdin reaches EOF.
func Run(ctx context.Context, opt Options) error {
	e, ln, err := start(ctx, opt)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if opt.Stdin != nil {
		go func() { io.Copy(io.Discard, opt.Stdin); cancel() }()
	}
	hs := &http.Server{Handler: e, ReadHeaderTimeout: 30 * time.Second}
	go hs.Serve(ln)
	fmt.Fprintf(opt.Ready, "TAILBOX_READY %s/?t=%s\n", e.origin, e.token)
	<-ctx.Done()
	e.log.add("", "info", "엔진을 끝내는 중")
	e.stop()
	sctx, scancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer scancel()
	return hs.Shutdown(sctx)
}

func start(ctx context.Context, opt Options) (*Engine, net.Listener, error) {
	if opt.ConfigDir == "" {
		opt.ConfigDir = DefaultConfigDir()
	}
	cfg, err := loadConfig(opt.ConfigDir)
	if err != nil {
		return nil, nil, fmt.Errorf("config: %w", err)
	}
	ln, err := net.Listen("tcp", opt.Listen)
	if err != nil {
		return nil, nil, err
	}
	e := &Engine{
		opt: opt, dir: opt.ConfigDir, token: randHex(16), origin: "http://" + ln.Addr().String(),
		log: newLogRing(1000), ctx: ctx, cfg: cfg, drives: map[string]*drive{}, ui: webdist.Handler(""),
	}
	e.routes()
	for _, dc := range cfg.Drives {
		e.drives[dc.ID] = e.startDrive(dc)
	}
	if cfg.Share.Enabled {
		if err := e.enableShare(ctx, cfg.Share, false); err != nil {
			e.log.add("", "error", "공유를 다시 켜지 못했어요: "+err.Error())
		}
	}
	e.log.add("", "info", fmt.Sprintf("TailBox %s 엔진 시작 (드라이브 %d개)", opt.Version, len(cfg.Drives)))
	return e, ln, nil
}

func (e *Engine) stop() {
	e.mu.Lock()
	if e.share != nil {
		e.share.Stop(context.Background())
		e.share = nil
	}
	drives := e.drives
	e.mu.Unlock()
	for _, d := range drives {
		d.cancel()
	}
	for _, d := range drives {
		select {
		case <-d.done:
		case <-time.After(3 * time.Second):
		}
	}
	e.browse.close()
}

func (e *Engine) saveLocked() error {
	b, _ := json.MarshalIndent(e.cfg, "", "  ")
	return writeFileAtomic(filepath.Join(e.dir, "config.json"), b)
}

func (e *Engine) statePath(id string) string { return filepath.Join(e.dir, "state", id+".json") }

func (e *Engine) startDrive(dc DriveConfig) *drive {
	ctx, cancel := context.WithCancel(e.ctx)
	spec, helpers := dc.Remote, e.opt.HelperDir
	s := syncer.New(syncer.Config{
		Local:       dc.Local,
		StatePath:   e.statePath(dc.ID),
		Hostname:    Hostname(),
		LocalRescan: 10 * time.Second,
		Connect:     func(ctx context.Context) (remote.Remote, error) { return remote.Connect(ctx, spec, helpers) },
		Log:         func(level, msg string) { e.log.add(dc.ID, level, msg) },
	})
	if dc.Paused {
		s.SetPaused(true)
	}
	d := &drive{DriveConfig: dc, s: s, cancel: cancel, done: make(chan struct{})}
	go func() { defer close(d.done); s.Run(ctx) }()
	return d
}

// Hostname is this machine's short name, used in conflict copy names.
func Hostname() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	return h
}

func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if t := r.URL.Query().Get("t"); r.URL.Path == "/" && t != "" {
		if subtle.ConstantTimeCompare([]byte(t), []byte(e.token)) != 1 {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "tb", Value: e.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		e.ui.ServeHTTP(w, r)
		return
	}
	if r.URL.Path != "/api/whoami" {
		if err := e.authorize(r); err != nil {
			fail(w, http.StatusUnauthorized, "unauthorized", err)
			return
		}
	}
	e.mux.ServeHTTP(w, r)
}

func (e *Engine) authorize(r *http.Request) error {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+e.token)) == 1 {
		return nil
	}
	c, err := r.Cookie("tb")
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(e.token)) != 1 {
		return errors.New("로그인이 필요해요")
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("Origin") != e.origin {
		return errors.New("다른 사이트에서 보낸 요청은 받지 않아요")
	}
	return nil
}

type handler func(r *http.Request) (any, error)

type httpError struct {
	status int
	code   string
	err    error
}

func (h *httpError) Error() string { return h.err.Error() }
func (h *httpError) Unwrap() error { return h.err }

func badRequest(format string, a ...any) error {
	return &httpError{400, "bad_request", fmt.Errorf(format, a...)}
}

func notFound(what string) error { return &httpError{404, "not_found", errors.New(what)} }

func (e *Engine) routes() {
	e.mux = http.NewServeMux()
	for pattern, h := range map[string]handler{
		"GET /api/whoami": func(*http.Request) (any, error) {
			return map[string]string{"mode": "console", "version": e.opt.Version}, nil
		},
		"GET /api/status":                       e.status,
		"GET /api/discover":                     e.discover,
		"POST /api/test":                        e.test,
		"POST /api/remote/list":                 e.remoteList,
		"POST /api/remote/size":                 e.remoteSize,
		"POST /api/drives":                      e.createDrive,
		"PATCH /api/drives/{id}":                e.patchDrive,
		"DELETE /api/drives/{id}":               e.deleteDrive,
		"POST /api/drives/{id}/sync":            e.driveAction(func(d *drive) { d.s.Kick() }),
		"POST /api/drives/{id}/reset":           e.driveAction(func(d *drive) { d.s.Reset() }),
		"POST /api/drives/{id}/open-trash":      e.openTrash,
		"POST /api/drives/{id}/confirm-deletes": e.confirmDeletes,
		"POST /api/drives/{id}/speedtest":       e.driveSpeedtest,
		"GET /api/share":                        e.getShare,
		"POST /api/share":                       e.setShare,
		"POST /api/open":                        e.open,
		"POST /api/pick-folder":                 e.pickFolder,
		"POST /api/ssh/install-key":             e.installKey,
		"GET /api/log":                          e.logLines,
	} {
		e.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := h(r)
			if err != nil {
				e.fail(w, err)
				return
			}
			reply(w, http.StatusOK, v)
		})
	}
	e.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, 404, "not_found", errors.New("no such endpoint"))
	})
}

func (e *Engine) fail(w http.ResponseWriter, err error) {
	var he *httpError
	var se *remote.SSHError
	switch {
	case errors.As(err, &he):
		fail(w, he.status, he.code, err)
	case errors.As(err, &se):
		fail(w, 502, "ssh_"+se.Kind, err)
	case errors.Is(err, remote.ErrUnauthorized):
		fail(w, 403, "remote_unauthorized", err)
	case errors.Is(err, remote.ErrNotFound):
		fail(w, 404, "not_found", err)
	case errors.Is(err, remote.ErrDisconnected):
		fail(w, 502, "disconnected", err)
	case errors.Is(err, context.DeadlineExceeded):
		fail(w, 504, "timeout", err)
	default:
		fail(w, 500, "internal", err)
	}
}

func fail(w http.ResponseWriter, status int, code string, err error) {
	reply(w, status, map[string]string{"error": err.Error(), "code": code})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v); err != nil && err != io.EOF {
		return badRequest("요청 본문을 읽지 못했어요: %v", err)
	}
	return nil
}

type tsInfo struct {
	Running bool    `json:"running"`
	Self    *tsSelf `json:"self"`
	Error   *string `json:"error"`
}

type tsSelf struct {
	Name    string `json:"name"`
	DNSName string `json:"dnsName"`
	IP      string `json:"ip"`
	User    string `json:"user"`
}

type tsCache struct {
	mu  sync.Mutex
	at  time.Time
	st  *tailscale.Status
	err error
}

func (c *tsCache) get(ctx context.Context, maxAge time.Duration) (*tailscale.Status, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) > maxAge {
		tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		c.st, c.err = tailscale.GetStatus(tctx)
		cancel()
		c.at = time.Now()
	}
	return c.st, c.err
}

func infoOf(st *tailscale.Status, err error) tsInfo {
	if err != nil {
		msg := err.Error()
		if errors.Is(err, tailscale.ErrNotInstalled) {
			msg = "Tailscale이 설치되어 있지 않아요. tailscale.com에서 설치하세요."
		}
		return tsInfo{Error: &msg}
	}
	info := tsInfo{Running: st.Running, Self: &tsSelf{st.Self.Name, st.Self.DNSName, st.Self.IP, st.Self.User}}
	if !st.Running {
		msg := "Tailscale이 꺼져 있어요 (" + st.BackendState + "). " + platform.Tray + "의 Tailscale에서 연결하세요."
		info.Error = &msg
	}
	return info
}

type driveJSON struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Local  string      `json:"local"`
	Remote remote.Spec `json:"remote"`
	syncer.Status
}

func (d *drive) json() driveJSON {
	st := d.s.Status()
	// The UI types these as arrays, never null.
	if st.Transfers == nil {
		st.Transfers = []syncer.Transfer{}
	}
	if st.Conflicts == nil {
		st.Conflicts = []string{}
	}
	if st.Failures == nil {
		st.Failures = []syncer.Failure{}
	}
	if st.Skipped == nil {
		st.Skipped = []string{}
	}
	return driveJSON{ID: d.ID, Name: d.Name, Local: d.Local, Remote: d.Remote, Status: st}
}

type shareStatus struct {
	Enabled     bool     `json:"enabled"`
	Folder      string   `json:"folder"`
	Port        int      `json:"port"`
	URL         string   `json:"url"`
	AllowUsers  []string `json:"allowUsers"`
	Error       *string  `json:"error"`
	PublicURL   string   `json:"publicUrl"`
	PublicError *string  `json:"publicError"`
}

func (e *Engine) status(r *http.Request) (any, error) {
	ts := infoOf(e.ts.get(r.Context(), 5*time.Second))
	e.mu.Lock()
	defer e.mu.Unlock()
	drives := []driveJSON{}
	for _, dc := range e.cfg.Drives {
		if d := e.drives[dc.ID]; d != nil {
			drives = append(drives, d.json())
		}
	}
	return map[string]any{"version": e.opt.Version, "tailscale": ts, "drives": drives, "share": e.shareStatusLocked()}, nil
}

func (e *Engine) shareStatusLocked() shareStatus {
	c := e.cfg.Share
	st := shareStatus{Enabled: e.share != nil, Folder: c.Folder, Port: c.Port, AllowUsers: c.AllowUsers}
	if st.AllowUsers == nil {
		st.AllowUsers = []string{}
	}
	if e.share != nil {
		st.URL, st.AllowUsers, st.PublicURL = e.share.URL, e.share.Allow, e.share.PublicURL
		if msg := e.share.PublicErr; msg != "" {
			st.PublicError = &msg
		}
	}
	if e.shareErr != "" {
		msg := e.shareErr
		st.Error = &msg
	}
	return st
}

func (e *Engine) driveByID(r *http.Request) (*drive, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	d := e.drives[r.PathValue("id")]
	if d == nil {
		return nil, notFound("그런 드라이브가 없어요")
	}
	return d, nil
}

func (e *Engine) driveAction(fn func(*drive)) handler {
	return func(r *http.Request) (any, error) {
		d, err := e.driveByID(r)
		if err != nil {
			return nil, err
		}
		fn(d)
		return map[string]bool{"ok": true}, nil
	}
}

func (e *Engine) createDrive(r *http.Request) (any, error) {
	var body struct {
		Name   string      `json:"name"`
		Remote remote.Spec `json:"remote"`
		Local  string      `json:"local"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || strings.ContainsAny(name, "/:") || name == "." || name == ".." {
		return nil, badRequest("드라이브 이름에는 / 나 : 를 쓸 수 없어요")
	}
	if err := validSpec(body.Remote, true); err != nil {
		return nil, err
	}
	local := body.Local
	if local == "" {
		local = filepath.Join(homeDir(), "TailBox", name)
	}
	local, err := filepath.Abs(expandHome(local))
	if err != nil {
		return nil, badRequest("로컬 폴더 경로가 이상해요: %v", err)
	}
	e.mu.Lock()
	for _, dc := range e.cfg.Drives {
		if within(local, dc.Local) || within(dc.Local, local) {
			e.mu.Unlock()
			return nil, &httpError{409, "overlap", fmt.Errorf("이 폴더는 드라이브 '%s'의 폴더(%s)와 겹쳐요", dc.Name, dc.Local)}
		}
	}
	e.mu.Unlock()
	if err := os.MkdirAll(local, 0o755); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := remote.EnsureRoot(ctx, body.Remote); err != nil {
		return nil, err
	}
	rem, err := remote.Connect(ctx, body.Remote, e.opt.HelperDir)
	if err != nil {
		return nil, err
	}
	info, err := rem.Init(ctx)
	rem.Close()
	if err != nil {
		return nil, err
	}

	dc := DriveConfig{ID: randHex(4), Name: name, Local: local, Remote: body.Remote}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.cfg.Drives = append(e.cfg.Drives, dc)
	if err := e.saveLocked(); err != nil {
		e.cfg.Drives = e.cfg.Drives[:len(e.cfg.Drives)-1]
		return nil, err
	}
	d := e.startDrive(dc)
	e.drives[dc.ID] = d
	e.log.add(dc.ID, "info", fmt.Sprintf("드라이브 '%s' 추가: %s ↔ %s (%s)", name, local, body.Remote, info.Name))
	return d.json(), nil
}

func validSpec(s remote.Spec, needPath bool) error {
	switch s.Kind {
	case "ssh":
		if s.Host == "" || strings.HasPrefix(s.Host, "-") {
			return badRequest("SSH 호스트가 비어 있어요")
		}
		if needPath && s.Path == "" {
			return badRequest("서버 폴더를 골라 주세요")
		}
	case "tailscale":
		if !strings.HasPrefix(s.URL, "https://") && !strings.HasPrefix(s.URL, "http://") {
			return badRequest("공유 주소는 https:// 로 시작해야 해요")
		}
	default:
		return badRequest("remote.kind는 ssh 또는 tailscale이어야 해요")
	}
	return nil
}

func (e *Engine) patchDrive(r *http.Request) (any, error) {
	var body struct {
		Paused *bool   `json:"paused"`
		Name   *string `json:"name"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	d, err := e.driveByID(r)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.cfg.Drives {
		dc := &e.cfg.Drives[i]
		if dc.ID != d.ID {
			continue
		}
		if body.Paused != nil {
			dc.Paused = *body.Paused
			d.s.SetPaused(*body.Paused)
		}
		if body.Name != nil && strings.TrimSpace(*body.Name) != "" {
			dc.Name = strings.TrimSpace(*body.Name)
		}
		d.DriveConfig = *dc
	}
	if err := e.saveLocked(); err != nil {
		return nil, err
	}
	return d.json(), nil
}

func (e *Engine) deleteDrive(r *http.Request) (any, error) {
	d, err := e.driveByID(r)
	if err != nil {
		return nil, err
	}
	d.cancel()
	select {
	case <-d.done:
	case <-time.After(5 * time.Second):
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.drives, d.ID)
	kept := e.cfg.Drives[:0]
	for _, dc := range e.cfg.Drives {
		if dc.ID != d.ID {
			kept = append(kept, dc)
		}
	}
	e.cfg.Drives = kept
	if err := e.saveLocked(); err != nil {
		return nil, err
	}
	os.Remove(e.statePath(d.ID))
	e.log.add("", "info", fmt.Sprintf("드라이브 '%s' 연결을 해제했어요 (파일은 양쪽에 그대로 있어요)", d.Name))
	return map[string]bool{"ok": true}, nil
}

func (e *Engine) confirmDeletes(r *http.Request) (any, error) {
	var body struct {
		Accept bool `json:"accept"`
	}
	if err := decode(r, &body); err != nil {
		return nil, err
	}
	d, err := e.driveByID(r)
	if err != nil {
		return nil, err
	}
	d.s.ConfirmDeletes(body.Accept)
	return map[string]bool{"ok": true}, nil
}

func (e *Engine) openTrash(r *http.Request) (any, error) {
	d, err := e.driveByID(r)
	if err != nil {
		return nil, err
	}
	dir := d.s.TrashDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, revealPath(r.Context(), dir)
}

func (e *Engine) driveSpeedtest(r *http.Request) (any, error) {
	d, err := e.driveByID(r)
	if err != nil {
		return nil, err
	}
	spec := d.Remote
	spec.ReadOnly = true
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	rem, err := remote.Connect(ctx, spec, e.opt.HelperDir)
	if err != nil {
		return nil, err
	}
	defer rem.Close()
	res, err := Speedtest(ctx, rem, spec, 16<<20)
	if err == nil {
		e.log.add(d.ID, "info", fmt.Sprintf("속도 측정: 받기 %.1f MB/s, 올리기 %.1f MB/s, 왕복 %.0f ms", res.DownMBps, res.UpMBps, res.RTTms))
	}
	return res, err
}

type LogLine struct {
	N     int64     `json:"n"`
	TS    time.Time `json:"ts"`
	Drive string    `json:"drive"`
	Level string    `json:"level"`
	Msg   string    `json:"msg"`
}

type logRing struct {
	mu    sync.Mutex
	lines []LogLine
	next  int64
	max   int
}

func newLogRing(max int) *logRing { return &logRing{max: max, next: 1} }

func (l *logRing) add(drive, level, msg string) {
	switch level {
	case "info", "warn", "error":
	case "warning":
		level = "warn"
	default:
		level = "info"
	}
	l.mu.Lock()
	line := LogLine{N: l.next, TS: time.Now(), Drive: drive, Level: level, Msg: msg}
	l.next++
	l.lines = append(l.lines, line)
	if len(l.lines) > l.max {
		l.lines = l.lines[len(l.lines)-l.max:]
	}
	l.mu.Unlock()
	fmt.Fprintf(os.Stderr, "%s %-5s %s %s\n", line.TS.Format("15:04:05"), level, drive, msg)
}

func (l *logRing) since(after int64) []LogLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []LogLine{}
	for _, ln := range l.lines {
		if ln.N > after {
			out = append(out, ln)
		}
	}
	return out
}

func (e *Engine) logLines(r *http.Request) (any, error) {
	var after int64
	fmt.Sscan(r.URL.Query().Get("after"), &after)
	return map[string]any{"lines": e.log.since(after)}, nil
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

func expandHome(p string) string {
	if p == "~" {
		return homeDir()
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(homeDir(), p[2:])
	}
	return p
}

func within(p, root string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
