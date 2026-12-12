package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"tailbox/internal/remote"
	"tailbox/internal/server"
	"tailbox/internal/tree"
)

const token = "t0k"

type fixture struct {
	root     string
	srv      *server.Server
	hs       *httptest.Server
	c        remote.Remote
	gzipPuts atomic.Int32
}

func start(t *testing.T, initialize bool) *fixture {
	t.Helper()
	root := t.TempDir()
	srv, err := server.New(server.Config{Root: root, Token: token, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if initialize {
		if err := srv.Init(); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{root: srv.Root(), srv: srv}
	f.hs = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.Header.Get("Content-Encoding") == "gzip" {
			f.gzipPuts.Add(1)
		}
		srv.ServeHTTP(w, r)
	}))
	f.c, err = remote.HTTP(f.hs.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.c.Close(); f.hs.Close(); srv.Close() })
	return f
}

func (f *fixture) write(t *testing.T, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(f.root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) raw(t *testing.T, method, pathQuery string, body io.Reader, hdr ...string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, f.hs.URL+pathQuery, body)
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultTransport.RoundTrip(req) // no transparent gunzip
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func upload(t *testing.T, c remote.Remote, p string, data []byte, mtime int64, cond string) (tree.Entry, error) {
	t.Helper()
	return c.Upload(context.Background(), p, mtime, bytes.NewReader(data), int64(len(data)), cond, nil)
}

func download(t *testing.T, c remote.Remote, p string) ([]byte, tree.Entry) {
	t.Helper()
	var buf bytes.Buffer
	e, err := c.Download(context.Background(), p, &buf, nil)
	if err != nil {
		t.Fatalf("download %s: %v", p, err)
	}
	return buf.Bytes(), e
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func randBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

var ctx = context.Background()

func TestInitAndRootID(t *testing.T) {
	f := start(t, false)
	if _, err := f.c.Ping(ctx); !errors.Is(err, remote.ErrNotInitialized) {
		t.Fatalf("ping before init: %v, want ErrNotInitialized", err)
	}
	if _, err := f.c.Tree(ctx, ""); !errors.Is(err, remote.ErrNotInitialized) {
		t.Fatalf("tree before init: %v, want ErrNotInitialized", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, ".tailbox")); !os.IsNotExist(err) {
		t.Fatal("plain requests must not create .tailbox")
	}
	a, err := f.c.Init(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.c.Init(ctx)
	if err != nil || a.RootID != b.RootID || !strings.Contains(a.RootID, ":") {
		t.Fatalf("init not idempotent or rootId not <id>:<ino>: %q %q %v", a.RootID, b.RootID, err)
	}
	if p, err := f.c.Ping(ctx); err != nil || p.RootID != a.RootID || p.App != "tailbox" {
		t.Fatalf("ping after init: %+v %v", p, err)
	}
}

func TestReplacedRootIsRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses to rename a folder a program holds open, so the root cannot be replaced under the server")
	}
	f := start(t, true)
	if err := os.Rename(f.root, f.root+".moved"); err != nil {
		t.Fatal(err)
	}
	os.Mkdir(f.root, 0o755)
	if _, err := f.c.Tree(ctx, ""); !errors.Is(err, remote.ErrDisconnected) {
		t.Fatalf("tree of a replaced root: %v, want ErrDisconnected (root_changed)", err)
	}
}

func TestTreeETagNotModifiedAndInvalidation(t *testing.T) {
	f := start(t, true)
	f.write(t, "a.txt", []byte("hello"))
	r1, err := f.c.Tree(ctx, "")
	if err != nil || len(r1.Entries) != 1 || r1.Entries[0].Path != "a.txt" || r1.ETag == "" {
		t.Fatalf("tree: %+v %v", r1, err)
	}
	r2, err := f.c.Tree(ctx, r1.ETag)
	if err != nil || !r2.NotModified {
		t.Fatalf("same etag must be 304: %+v %v", r2, err)
	}
	if _, err := upload(t, f.c, "b.txt", []byte("x"), time.Now().UnixNano(), "absent"); err != nil {
		t.Fatal(err)
	}
	r3, err := f.c.Tree(ctx, r1.ETag)
	if err != nil || r3.NotModified || len(r3.Entries) != 2 {
		t.Fatalf("tree after upload must be fresh: %+v %v", r3, err)
	}
	resp := f.raw(t, "GET", "/api/v1/tree", nil, "Accept-Encoding", "gzip")
	if resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("ETag") != `"`+r3.ETag+`"` {
		t.Fatalf("tree must be gzip with ETag header: %v", resp.Header)
	}
}

func TestTreeReportsOpaque(t *testing.T) {
	f := start(t, true)
	f.write(t, "real.txt", []byte("x"))
	os.Symlink("real.txt", filepath.Join(f.root, "link"))
	r, err := f.c.Tree(ctx, "")
	if err != nil || len(r.Opaque) != 1 || r.Opaque[0] != "link" {
		t.Fatalf("symlink must be opaque: %+v %v", r, err)
	}
}

func TestWaitWakesOnDiskChange(t *testing.T) {
	f := start(t, true)
	r, _ := f.c.Tree(ctx, "")
	done := make(chan bool, 1)
	began := time.Now()
	go func() {
		changed, err := f.c.Wait(ctx, r.ETag)
		done <- changed && err == nil
	}()
	time.Sleep(300 * time.Millisecond)
	f.write(t, "new.txt", []byte("x"))
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("wait returned without a change")
		}
		if d := time.Since(began); d > 3*time.Second {
			t.Fatalf("wait took %s, want about 1 s", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not wake up")
	}
	resp := f.raw(t, "GET", "/api/v1/wait?timeout=1&etag="+"nomatch", nil)
	if resp.StatusCode != 200 {
		t.Fatalf("stale etag must return 200 at once, got %d", resp.StatusCode)
	}
	cur, _ := f.c.Tree(ctx, "")
	resp = f.raw(t, "GET", "/api/v1/wait?timeout=1&etag="+cur.ETag, nil)
	if resp.StatusCode != 204 {
		t.Fatalf("unchanged tree must time out with 204, got %d", resp.StatusCode)
	}
}

func TestDownloadRangeAndAdaptiveGzip(t *testing.T) {
	f := start(t, true)
	text := bytes.Repeat([]byte("TailBox syncs text files fast. "), 8000)
	noise := randBytes(200 << 10)
	f.write(t, "text.txt", text)
	f.write(t, "noise.bin", noise)

	resp := f.raw(t, "GET", "/api/v1/file?path=text.txt", nil, "Accept-Encoding", "gzip")
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Fatal("compressible file must be sent gzip")
	}
	resp = f.raw(t, "GET", "/api/v1/file?path=noise.bin", nil, "Accept-Encoding", "gzip")
	if resp.Header.Get("Content-Encoding") != "" || resp.ContentLength != int64(len(noise)) {
		t.Fatalf("random bytes must be sent as-is: %v", resp.Header)
	}
	resp = f.raw(t, "GET", "/api/v1/file?path=text.txt", nil, "Accept-Encoding", "gzip", "Range", "bytes=10-19")
	got, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 206 || resp.Header.Get("Content-Encoding") != "" || !bytes.Equal(got, text[10:20]) {
		t.Fatalf("range: status %d enc %q body %q", resp.StatusCode, resp.Header.Get("Content-Encoding"), got)
	}

	for name, want := range map[string][]byte{"text.txt": text, "noise.bin": noise} {
		data, e := download(t, f.c, name)
		st, _ := os.Stat(filepath.Join(f.root, name))
		if !bytes.Equal(data, want) || e.Size != int64(len(want)) || e.Mtime != st.ModTime().UnixNano() {
			t.Fatalf("%s: download mismatch (size %d, mtime %d vs %d)", name, e.Size, e.Mtime, st.ModTime().UnixNano())
		}
	}
}

func TestUploadPreconditionTrashAndGzip(t *testing.T) {
	f := start(t, true)
	text := bytes.Repeat([]byte("line of a log file\n"), 10000)
	mt := time.Date(2025, 1, 2, 3, 4, 5, 123456789, time.UTC).UnixNano()
	e, err := upload(t, f.c, "dir/sub/log.txt", text, mt, "absent")
	if err != nil {
		t.Fatal(err)
	}
	if e.Size != int64(len(text)) || e.Mtime != mt/1000*1000 || e.Path != "dir/sub/log.txt" {
		t.Fatalf("entry: %+v", e)
	}
	if f.gzipPuts.Load() != 1 {
		t.Fatal("compressible upload must be sent gzip")
	}
	if _, err := upload(t, f.c, "dir/sub/log.txt", []byte("other"), mt, "absent"); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("absent precondition on an existing file: %v, want ErrPrecondition", err)
	}
	if _, err := upload(t, f.c, "dir/sub/log.txt", []byte("other"), mt, "f:1:1"); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("wrong f: precondition: %v", err)
	}
	if _, err := upload(t, f.c, "dir/sub/log.txt", []byte("v2"), mt+1e9, tree.Cond(&e)); err != nil {
		t.Fatalf("matching precondition: %v", err)
	}
	if got, _ := download(t, f.c, "dir/sub/log.txt"); string(got) != "v2" {
		t.Fatalf("replace failed: %q", got)
	}
	old, err := os.ReadFile(filepath.Join(f.root, ".tailbox/trash", time.Now().Format("2006-01-02"), "dir/sub/log.txt"))
	if err != nil || !bytes.Equal(old, text) {
		t.Fatalf("replaced version must be kept in trash: %v", err)
	}
	if _, err := upload(t, f.c, "noise.bin", randBytes(100<<10), mt, ""); err != nil || f.gzipPuts.Load() != 1 {
		t.Fatalf("random upload must not be gzip: %v, gzip puts %d", err, f.gzipPuts.Load())
	}

	resp := f.raw(t, "PUT", "/api/v1/file?path=short.txt&mtime=1&size=10", strings.NewReader("12345"))
	if resp.StatusCode != 400 {
		t.Fatalf("size mismatch: %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(f.root, "short.txt")); !os.IsNotExist(err) {
		t.Fatal("short upload was committed")
	}
	if resp := f.raw(t, "PUT", "/api/v1/file?path=web.txt&mtime=1000&if=absent", strings.NewReader("hi")); resp.StatusCode != 200 {
		t.Fatalf("upload without size=: %d", resp.StatusCode)
	}
	if resp := f.raw(t, "PUT", "/api/v1/file?path=web.txt&mtime=1000&if=absent", strings.NewReader("hi")); resp.StatusCode != 409 {
		t.Fatalf("if=absent over an existing file: %d", resp.StatusCode)
	}
	readErr := errors.New("file changed under the syncer")
	_, err = f.c.Upload(ctx, "torn.txt", mt, io.MultiReader(strings.NewReader("abc"), errReader{readErr}), 10, "", nil)
	if !errors.Is(err, readErr) || errors.Is(err, remote.ErrDisconnected) {
		t.Fatalf("source read error: %v", err)
	}
	if _, err := f.c.Ping(ctx); err != nil {
		t.Fatalf("the client must still work after a source error: %v", err)
	}
	_, err = f.c.Upload(ctx, "grow.txt", mt, strings.NewReader("123456"), 3, "", nil)
	if !errors.Is(err, remote.ErrSourceChanged) {
		t.Fatalf("grown source: %v", err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		left := ""
		ents, _ := os.ReadDir(f.root)
		for _, de := range ents {
			if strings.HasSuffix(de.Name(), ".tbpart") {
				left = de.Name()
			}
		}
		if left == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("temp file left behind: %s", left)
		}
	}
}

func TestDeleteToTrashAndEmptyDirRule(t *testing.T) {
	f := start(t, true)
	f.write(t, "a.txt", []byte("a"))
	f.write(t, "full/keep.txt", []byte("k"))
	f.write(t, "junk/.DS_Store", []byte("j"))
	day := filepath.Join(f.root, ".tailbox/trash", time.Now().Format("2006-01-02"))

	if err := f.c.Delete(ctx, "a.txt", "f:9:9"); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("delete with a wrong belief: %v", err)
	}
	if err := f.c.Delete(ctx, "a.txt", ""); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(day, "a.txt")); err != nil || string(b) != "a" {
		t.Fatalf("deleted file must be in trash: %v", err)
	}
	f.write(t, "a.txt", []byte("a2"))
	f.c.Delete(ctx, "a.txt", "")
	if _, err := os.Stat(filepath.Join(day, "a (2).txt")); err != nil {
		t.Fatalf("second delete must get a (2) suffix: %v", err)
	}
	if err := f.c.Delete(ctx, "a.txt", ""); err != nil {
		t.Fatalf("deleting an absent path must succeed: %v", err)
	}
	if err := f.c.Delete(ctx, "full", "emptydir"); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("emptydir on a non-empty dir: %v", err)
	}
	if err := f.c.Delete(ctx, "full", "dir"); err == nil || errors.Is(err, remote.ErrNotFound) {
		t.Fatalf("non-empty dir must be refused (not_empty): %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "full/keep.txt")); err != nil {
		t.Fatal("non-empty dir was deleted")
	}
	if err := f.c.Delete(ctx, "junk", "emptydir"); err != nil {
		t.Fatalf("dir holding only ignored names must delete: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "junk")); !os.IsNotExist(err) {
		t.Fatal("junk dir still there")
	}
}

func TestMoveAndMkdir(t *testing.T) {
	f := start(t, true)
	f.write(t, "a.txt", []byte("a"))
	f.write(t, "b.txt", []byte("b"))
	st, _ := os.Stat(filepath.Join(f.root, "a.txt"))
	cond := tree.Cond(&tree.Entry{Kind: tree.File, Size: 1, Mtime: st.ModTime().UnixNano()})
	if err := f.c.Move(ctx, "a.txt", "b.txt", cond); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("move onto an existing file: %v", err)
	}
	if err := f.c.Move(ctx, "a.txt", "new/deep/a.txt", "f:5:5"); !errors.Is(err, remote.ErrPrecondition) {
		t.Fatalf("move with a wrong belief: %v", err)
	}
	if err := f.c.Move(ctx, "a.txt", "new/deep/a.txt", cond); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(f.root, "new/deep/a.txt")); err != nil || string(b) != "a" {
		t.Fatal("moved file missing")
	}
	if err := f.c.Move(ctx, "missing", "x", ""); !errors.Is(err, remote.ErrNotFound) {
		t.Fatalf("move of a missing path: %v", err)
	}
	if err := f.c.Mkdir(ctx, "m/n"); err != nil || f.c.Mkdir(ctx, "m/n") != nil {
		t.Fatalf("mkdir must be idempotent: %v", err)
	}
	if err := f.c.Mkdir(ctx, "b.txt"); err == nil {
		t.Fatal("mkdir over a file must fail")
	}
}

func TestPathsCannotEscapeRoot(t *testing.T) {
	f := start(t, true)
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret"), []byte("s"), 0o644)
	os.Symlink(outside, filepath.Join(f.root, "out"))

	for _, q := range []string{
		"/api/v1/file?path=../etc/passwd",
		"/api/v1/file?path=%2e%2e/x",
		"/api/v1/file?path=a/../../x",
		"/api/v1/file?path=.tailbox/id",
		"/api/v1/file?path=out/secret",
		"/api/v1/list?path=out",
	} {
		if resp := f.raw(t, "GET", q, nil); resp.StatusCode != 400 {
			t.Errorf("GET %s: %d, want 400", q, resp.StatusCode)
		}
	}
	if _, err := upload(t, f.c, "out/planted", []byte("x"), 1, ""); err == nil {
		t.Fatal("upload through an escaping symlink must fail")
	}
	if _, err := os.Stat(filepath.Join(outside, "planted")); !os.IsNotExist(err) {
		t.Fatal("a file was written outside the root")
	}
	if err := f.c.Move(ctx, "../x", "y", ""); err == nil {
		t.Fatal("move with .. must fail")
	}
	req, _ := http.NewRequest("GET", f.hs.URL+"/api/v1/ping", nil)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 401 {
		t.Fatalf("missing token must be 401: %v", err)
	}
}

func TestNFDNamesOnDisk(t *testing.T) {
	f := start(t, true)
	dirNFD, fileNFD := norm.NFD.String("보고서"), norm.NFD.String("초안.txt")
	if dirNFD == "보고서" {
		t.Fatal("test needs a decomposable name")
	}
	f.write(t, filepath.Join(dirNFD, fileNFD), []byte("v1"))

	r, _ := f.c.Tree(ctx, "")
	keys := map[string]bool{}
	for _, e := range r.Entries {
		keys[e.Path] = true
	}
	if !keys["보고서/초안.txt"] {
		t.Fatalf("tree must key by NFC: %v", keys)
	}
	if got, _ := download(t, f.c, "보고서/초안.txt"); string(got) != "v1" {
		t.Fatalf("download by NFC key: %q", got)
	}
	st, _ := os.Stat(filepath.Join(f.root, dirNFD, fileNFD))
	cond := tree.Cond(&tree.Entry{Kind: tree.File, Size: 2, Mtime: st.ModTime().UnixNano()})
	if _, err := upload(t, f.c, "보고서/초안.txt", []byte("v2"), 1e18, cond); err != nil {
		t.Fatal(err)
	}
	if _, err := upload(t, f.c, "보고서/새 파일.txt", []byte("n"), 1e18, "absent"); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(f.root)
	if len(ents) != 2 {
		t.Fatalf("NFC upload created a duplicate folder: %v", ents)
	}
	inner, _ := os.ReadDir(filepath.Join(f.root, dirNFD))
	if len(inner) != 2 {
		t.Fatalf("want the NFD file replaced plus one new file, got %v", inner)
	}
	if b, _ := os.ReadFile(filepath.Join(f.root, dirNFD, fileNFD)); string(b) != "v2" {
		t.Fatal("upload did not replace the NFD-named file")
	}
	list, err := f.c.List(ctx, "보고서")
	if err != nil || len(list) != 2 {
		t.Fatalf("list by NFC: %v %v", list, err)
	}
}

func TestReadOnlyBrowse(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "x.txt"), []byte("x"), 0o644)
	srv, _ := server.New(server.Config{Root: root, Token: token, ReadOnly: true})
	defer srv.Close()
	hs := httptest.NewServer(srv)
	defer hs.Close()
	c, _ := remote.HTTP(hs.URL, token)
	if l, err := c.List(ctx, ""); err != nil || len(l) != 1 {
		t.Fatalf("read-only list without init: %v %v", l, err)
	}
	if _, err := upload(t, c, "y.txt", []byte("y"), 1, ""); !errors.Is(err, remote.ErrUnauthorized) {
		t.Fatalf("read-only upload: %v", err)
	}
	if _, err := c.Init(ctx); err == nil {
		t.Fatal("read-only init must fail")
	}
	if _, err := os.Stat(filepath.Join(root, ".tailbox")); !os.IsNotExist(err) {
		t.Fatal("read-only server wrote .tailbox")
	}
}

func TestShareIdentity(t *testing.T) {
	root := t.TempDir()
	srv, _ := server.New(server.Config{Root: root, Identity: true, Allow: []string{"me@example.com"}})
	defer srv.Close()
	srv.Init()
	hs := httptest.NewServer(srv)
	defer hs.Close()
	get := func(method, login, origin string) int {
		req, _ := http.NewRequest(method, hs.URL+"/api/v1/mkdir?path=d", nil)
		if method == "GET" {
			req, _ = http.NewRequest(method, hs.URL+"/api/v1/ping", nil)
		}
		req.Header.Set("Tailscale-User-Login", login)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if s := get("GET", "me@example.com", ""); s != 200 {
		t.Fatalf("allowed user: %d", s)
	}
	if s := get("GET", "other@example.com", ""); s != 401 {
		t.Fatalf("other user: %d", s)
	}
	if s := get("POST", "me@example.com", "https://evil.example"); s != 403 {
		t.Fatalf("cross-origin write: %d", s)
	}
	if s := get("POST", "me@example.com", hs.URL); s != 200 {
		t.Fatalf("same-origin write: %d", s)
	}
}

func TestPasswordHash(t *testing.T) {
	h, err := server.NewPasswordHash("correct horse")
	if err != nil || !strings.HasPrefix(string(h), "pbkdf2-sha256$600000$") || strings.Count(string(h), "$") != 3 {
		t.Fatalf("hash format: %q %v", h, err)
	}
	if !h.Verify("correct horse") || h.Verify("correct horsE") || h.Verify("") {
		t.Fatal("verify must accept only the password")
	}
	if h2, _ := server.NewPasswordHash("correct horse"); h2 == h {
		t.Fatal("two hashes of one password must differ (random salt)")
	}
	if server.PasswordHash("").Verify("") || server.PasswordHash("pbkdf2-sha256$x$y$z").Verify("x") {
		t.Fatal("a malformed hash must verify nothing")
	}
}

// publicLink is the public door: a read-only server behind a password,
// mounted under /tailbox. httptest requests come from loopback, like
// tailscaled's.
func publicLink(t *testing.T) *httptest.Server {
	t.Helper()
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "report.pdf"), []byte("pdf bytes"), 0o644)
	hash, err := server.NewPasswordHash("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(server.Config{Root: root, Password: hash, ReadOnly: true, Prefix: "/tailbox", Name: "imac"})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(func() { hs.Close(); srv.Close() })
	return hs
}

func call(t *testing.T, hs *httptest.Server, method, path, body string, hdr ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, hs.URL+path, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestPublicLinkLogin(t *testing.T) {
	hs := publicLink(t)
	login := func(pw string, hdr ...string) *http.Response {
		resp, _ := call(t, hs, "POST", "/api/login", `{"password":"`+pw+`"}`, hdr...)
		return resp
	}

	if _, b := call(t, hs, "GET", "/api/whoami", ""); !strings.Contains(b, `"mode":"login"`) || !strings.Contains(b, `"name":"imac"`) {
		t.Fatalf("whoami before login: %s", b)
	}
	if resp := login("wrong guess"); resp.StatusCode != 401 || len(resp.Cookies()) != 0 {
		t.Fatalf("wrong password: %d, cookies %v", resp.StatusCode, resp.Cookies())
	}
	if resp := login("correct horse", "Origin", "https://evil.example"); resp.StatusCode != 403 || len(resp.Cookies()) != 0 {
		t.Fatalf("cross-origin login: %d", resp.StatusCode)
	}
	resp := login("correct horse")
	cs := resp.Cookies()
	if resp.StatusCode != 200 || len(cs) != 1 {
		t.Fatalf("right password: %d %v", resp.StatusCode, cs)
	}
	c := cs[0]
	if c.Name != "tailbox_session" || len(c.Value) != 64 || c.Path != "/tailbox/" || !c.HttpOnly || !c.Secure ||
		c.SameSite != http.SameSiteLaxMode || c.MaxAge != 0 || !c.Expires.IsZero() {
		t.Fatalf("session cookie: %+v", c)
	}
	session := "tailbox_session=" + c.Value

	if _, b := call(t, hs, "GET", "/api/whoami", "", "Cookie", session); !strings.Contains(b, `"mode":"files"`) ||
		!strings.Contains(b, `"readOnly":true`) || !strings.Contains(b, `"canLogout":true`) || !strings.Contains(b, `"user":""`) {
		t.Fatalf("whoami after login: %s", b)
	}
	if resp, b := call(t, hs, "GET", "/api/v1/list?path=", "", "Cookie", session); resp.StatusCode != 200 || !strings.Contains(b, "report.pdf") {
		t.Fatalf("list with session: %d %s", resp.StatusCode, b)
	}
	if resp, b := call(t, hs, "GET", "/api/v1/file?path=report.pdf&dl=1", "", "Cookie", session); resp.StatusCode != 200 || b != "pdf bytes" {
		t.Fatalf("download with session: %d %q", resp.StatusCode, b)
	}
	for _, p := range []string{"/api/v1/list?path=", "/api/v1/file?path=report.pdf"} {
		if resp, _ := call(t, hs, "GET", p, ""); resp.StatusCode != 401 {
			t.Fatalf("%s without session: %d", p, resp.StatusCode)
		}
		if resp, _ := call(t, hs, "GET", p, "", "Cookie", "tailbox_session=forged"); resp.StatusCode != 401 {
			t.Fatalf("%s with a made-up session: %d", p, resp.StatusCode)
		}
	}
	if resp, b := call(t, hs, "POST", "/api/v1/mkdir?path=new", "", "Cookie", session); resp.StatusCode != 403 || !strings.Contains(b, `"read_only"`) {
		t.Fatalf("mkdir on the public link: %d %s", resp.StatusCode, b)
	}
	if resp, b := call(t, hs, "PUT", "/api/v1/file?path=x.txt&mtime=1", "x", "Cookie", session); resp.StatusCode != 403 || !strings.Contains(b, `"read_only"`) {
		t.Fatalf("upload on the public link: %d %s", resp.StatusCode, b)
	}

	if resp, b := call(t, hs, "POST", "/api/logout", "", "Cookie", session); resp.StatusCode != 200 || len(resp.Cookies()) != 1 || resp.Cookies()[0].MaxAge >= 0 {
		t.Fatalf("logout must clear the cookie: %d %s %v", resp.StatusCode, b, resp.Cookies())
	}
	if resp, _ := call(t, hs, "GET", "/api/v1/list?path=", "", "Cookie", session); resp.StatusCode != 401 {
		t.Fatalf("list after logout: %d", resp.StatusCode)
	}
	if _, b := call(t, hs, "GET", "/api/whoami", "", "Cookie", session); !strings.Contains(b, `"mode":"login"`) {
		t.Fatalf("whoami after logout: %s", b)
	}
}

func TestPublicLinkIgnoresTailscaleIdentity(t *testing.T) {
	hs := publicLink(t)
	forged := []string{"Tailscale-User-Login", "me@example.com"}
	if resp, _ := call(t, hs, "GET", "/api/v1/list?path=", "", forged...); resp.StatusCode != 401 {
		t.Fatalf("identity header on the public link: %d", resp.StatusCode)
	}
	if _, b := call(t, hs, "GET", "/api/whoami", "", forged...); !strings.Contains(b, `"mode":"login"`) {
		t.Fatalf("identity header must not log in: %s", b)
	}
}

func TestPublicLinkLimitsGuessing(t *testing.T) {
	hs := publicLink(t)
	login := func(pw, addr string) int {
		resp, _ := call(t, hs, "POST", "/api/login", `{"password":"`+pw+`"}`, "X-Forwarded-For", addr)
		return resp.StatusCode
	}
	for i := 1; i <= 5; i++ {
		if s := login("guess", "203.0.113.7"); s != 401 {
			t.Fatalf("wrong attempt %d: %d", i, s)
		}
	}
	if s := login("guess", "203.0.113.7"); s != 429 {
		t.Fatalf("sixth wrong attempt from one address: %d, want 429", s)
	}
	if s := login("correct horse", "203.0.113.7"); s != 429 {
		t.Fatalf("a blocked address must not get to try the password: %d", s)
	}
	if s := login("guess", "198.51.100.2"); s != 401 {
		t.Fatalf("another address is counted on its own: %d", s)
	}
}

func TestUIBaseFollowsMount(t *testing.T) {
	hs := publicLink(t)
	for _, p := range []string{"/", "/some/route"} {
		if resp, b := call(t, hs, "GET", p, ""); resp.StatusCode != 200 || !strings.Contains(b, `<base href="/tailbox/">`) {
			t.Fatalf("GET %s under /tailbox: %d, no base tag", p, resp.StatusCode)
		}
	}
	srv, _ := server.New(server.Config{Root: t.TempDir(), Token: token})
	defer srv.Close()
	plain := httptest.NewServer(srv)
	defer plain.Close()
	if _, b := call(t, plain, "GET", "/", ""); !strings.Contains(b, `<base href="/">`) {
		t.Fatal("a root-mounted UI must get <base href=\"/\">")
	}
}

func TestSpeedtest(t *testing.T) {
	f := start(t, true)
	resp := f.raw(t, "GET", "/api/v1/speedtest?bytes=1000000", nil, "Accept-Encoding", "gzip")
	b, _ := io.ReadAll(resp.Body)
	if len(b) != 1000000 || resp.Header.Get("Content-Encoding") != "" {
		t.Fatalf("speedtest down: %d bytes, enc %q", len(b), resp.Header.Get("Content-Encoding"))
	}
	if resp := f.raw(t, "GET", "/api/v1/speedtest?bytes=999999999999", nil); resp.StatusCode != 400 {
		t.Fatal("speedtest must cap at 256 MiB")
	}
	resp = f.raw(t, "PUT", "/api/v1/speedtest", bytes.NewReader(make([]byte, 12345)))
	b, _ = io.ReadAll(resp.Body)
	if !strings.Contains(string(b), `"bytes":12345`) {
		t.Fatalf("speedtest up: %s", b)
	}
}

func TestSettlingFilesAreOpaqueUntilQuiet(t *testing.T) {
	root := t.TempDir()
	srv, err := server.New(server.Config{Root: root, Token: "t", Settle: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c, _ := remote.HTTP(ts.URL, "t")
	if _, err := c.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "train.log"), []byte("epoch 1"), 0o644)
	r1, _ := c.Tree(context.Background(), "")
	if len(r1.Entries) != 0 || len(r1.Opaque) != 1 {
		t.Fatalf("fresh file must be opaque, got entries=%v opaque=%v", r1.Entries, r1.Opaque)
	}
	time.Sleep(1100 * time.Millisecond) // past Settle and the 1 s tree cache
	r2, _ := c.Tree(context.Background(), "")
	if len(r2.Entries) != 1 || r2.ETag == r1.ETag {
		t.Fatalf("settled file must appear with a new etag, got %v", r2.Entries)
	}
}

func TestRecursiveDeleteForWebUI(t *testing.T) {
	root := t.TempDir()
	srv, _ := server.New(server.Config{Root: root, Token: "t"})
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c, _ := remote.HTTP(ts.URL, "t")
	c.Init(context.Background())
	os.MkdirAll(filepath.Join(root, "d", "e"), 0o755)
	os.WriteFile(filepath.Join(root, "d", "e", "f"), []byte("x"), 0o644)
	req, _ := http.NewRequest("POST", ts.URL+"/api/v1/delete?path=d&recursive=1", nil)
	req.Header.Set("Authorization", "Bearer t")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("recursive delete: %v %v", err, res.Status)
	}
	if _, err := os.Stat(filepath.Join(root, "d")); !os.IsNotExist(err) {
		t.Fatal("folder still there")
	}
	matches, _ := filepath.Glob(filepath.Join(root, ".tailbox", "trash", "*", "d", "e", "f"))
	if len(matches) != 1 {
		t.Fatal("folder contents must be in trash")
	}
}
