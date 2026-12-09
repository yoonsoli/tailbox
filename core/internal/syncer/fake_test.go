package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/text/unicode/norm"

	"tailbox/internal/remote"
	"tailbox/internal/tree"
)

type fakeRemote struct {
	root string
	mu   sync.Mutex
}

func (f *fakeRemote) id() (string, error) {
	b, err := os.ReadFile(filepath.Join(f.root, ".tailbox", "id"))
	if err != nil {
		return "", remote.ErrNotInitialized
	}
	fi, err := os.Stat(f.root)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s:%d", strings.TrimSpace(string(b)), fi.Sys().(*syscall.Stat_t).Ino), nil
}

func (f *fakeRemote) Ping(context.Context) (remote.Info, error) {
	id, err := f.id()
	return remote.Info{App: "tailbox", RootID: id}, err
}

func (f *fakeRemote) Init(ctx context.Context) (remote.Info, error) {
	os.MkdirAll(filepath.Join(f.root, ".tailbox"), 0o755)
	if fh, err := os.OpenFile(filepath.Join(f.root, ".tailbox", "id"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644); err == nil {
		fh.WriteString(randHex(8))
		fh.Close()
	}
	return f.Ping(ctx)
}

func (f *fakeRemote) Tree(_ context.Context, etag string) (remote.TreeResult, error) {
	if _, err := f.id(); err != nil {
		return remote.TreeResult{}, err
	}
	snap, err := tree.Scan(f.root)
	if err != nil {
		return remote.TreeResult{}, err
	}
	sum := sha256.Sum256([]byte(snap.Entries.ETag() + strings.Join(snap.Opaque, "\x00")))
	tag := hex.EncodeToString(sum[:8])
	if tag == etag {
		return remote.TreeResult{ETag: tag, NotModified: true}, nil
	}
	return remote.TreeResult{ETag: tag, Entries: snap.Entries.Sorted(), Opaque: snap.Opaque}, nil
}

func (f *fakeRemote) disk(key string) string {
	p := f.root
	for _, c := range strings.Split(key, "/") {
		name := c
		if des, err := os.ReadDir(p); err == nil {
			for _, de := range des {
				if norm.NFC.String(de.Name()) == c {
					name = de.Name()
					break
				}
			}
		}
		p = filepath.Join(p, name)
	}
	return p
}

func (f *fakeRemote) stat(key string) (*tree.Entry, string) {
	d := f.disk(key)
	fi, err := os.Lstat(d)
	if err != nil {
		return nil, d
	}
	e, _ := entryOf(key, fi)
	return e, d
}

func (f *fakeRemote) matches(cond string, cur *tree.Entry, disk string) bool {
	if cond != "emptydir" {
		return tree.Matches(cond, cur)
	}
	return cur != nil && cur.Kind == tree.Dir && emptyDir(disk)
}

func emptyDir(disk string) bool {
	des, err := os.ReadDir(disk)
	if err != nil {
		return false
	}
	for _, de := range des {
		if !tree.Ignored(de.Name()) {
			return false
		}
	}
	return true
}

func (f *fakeRemote) trash(disk, key string) error {
	dst := filepath.Join(f.root, ".tailbox", "trash", time.Now().Format("2006-01-02"), key)
	os.MkdirAll(filepath.Dir(dst), 0o755)
	ext := path.Ext(dst)
	for i := 2; ; i++ {
		if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
			break
		}
		dst = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(dst, ext), i, ext)
	}
	return os.Rename(disk, dst)
}

func (f *fakeRemote) Hash(_ context.Context, key string) (string, error) {
	b, err := os.ReadFile(f.disk(key))
	if err != nil {
		return "", remote.ErrNotFound
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func (f *fakeRemote) Wait(ctx context.Context, etag string) (bool, error) {
	for range 50 {
		res, err := f.Tree(ctx, etag)
		if err != nil {
			return false, err
		}
		if !res.NotModified {
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return false, nil
}

func (f *fakeRemote) List(context.Context, string) ([]remote.ListEntry, error) {
	return nil, errors.New("not used by the syncer")
}

func (f *fakeRemote) Download(_ context.Context, key string, w io.Writer, progress func(int64)) (tree.Entry, error) {
	if _, err := f.id(); err != nil {
		return tree.Entry{}, err
	}
	fh, err := os.Open(f.disk(key))
	if err != nil {
		return tree.Entry{}, remote.ErrNotFound
	}
	defer fh.Close()
	fi, _ := fh.Stat()
	n, err := io.Copy(w, fh)
	if err != nil {
		return tree.Entry{}, err
	}
	if n != fi.Size() {
		return tree.Entry{}, remote.ErrPrecondition
	}
	progress(n)
	return tree.Entry{Path: key, Kind: tree.File, Size: n, Mtime: fi.ModTime().UnixNano()}, nil
}

func (f *fakeRemote) Upload(_ context.Context, key string, mtime int64, r io.Reader, size int64, cond string, progress func(int64)) (tree.Entry, error) {
	if _, err := f.id(); err != nil {
		return tree.Entry{}, err
	}
	target := f.disk(key)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return tree.Entry{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".*.tbpart")
	if err != nil {
		return tree.Entry{}, err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, r)
	tmp.Close()
	if err != nil {
		return tree.Entry{}, err
	}
	if n != size {
		return tree.Entry{}, fmt.Errorf("400: got %d of %d bytes", n, size)
	}
	progress(n)
	mt := time.Unix(0, mtime)
	os.Chtimes(tmp.Name(), mt, mt)
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, _ := f.stat(key)
	if !f.matches(cond, cur, target) {
		return tree.Entry{}, remote.ErrPrecondition
	}
	if cur == nil {
		if err := os.Link(tmp.Name(), target); err != nil {
			return tree.Entry{}, remote.ErrPrecondition
		}
	} else {
		trash := filepath.Join(f.root, ".tailbox", "trash", time.Now().Format("2006-01-02"), key+"."+randHex(4))
		os.MkdirAll(filepath.Dir(trash), 0o755)
		os.Link(target, trash)
		if err := os.Rename(tmp.Name(), target); err != nil {
			return tree.Entry{}, err
		}
	}
	e, _ := f.stat(key)
	return *e, nil
}

func (f *fakeRemote) Mkdir(_ context.Context, key string) error {
	if _, err := f.id(); err != nil {
		return err
	}
	return os.MkdirAll(f.disk(key), 0o755)
}

func (f *fakeRemote) Delete(_ context.Context, key, cond string) error {
	if _, err := f.id(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, disk := f.stat(key)
	if cur == nil {
		return nil
	}
	if !f.matches(cond, cur, disk) || cur.Kind == tree.Dir && !emptyDir(disk) {
		return remote.ErrPrecondition
	}
	return f.trash(disk, key)
}

func (f *fakeRemote) Move(_ context.Context, from, to, cond string) error {
	if _, err := f.id(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, src := f.stat(from)
	if cur == nil && cond == "" {
		return remote.ErrNotFound
	}
	if !f.matches(cond, cur, src) {
		return remote.ErrPrecondition
	}
	dst := f.disk(to)
	if fi, err := os.Lstat(dst); err == nil {
		si, _ := os.Lstat(src)
		if !os.SameFile(fi, si) {
			return remote.ErrPrecondition
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.Rename(src, dst)
}

func (f *fakeRemote) Close() error { return nil }

type probe struct {
	remote.Remote
	mu         sync.Mutex
	calls      map[string]int
	uploads    map[string]int
	up, down   int64
	failUpload map[string]error
	onUpload   func(key string)
	extraTree  []tree.Entry
}

func newProbe(r remote.Remote) *probe {
	return &probe{Remote: r, calls: map[string]int{}, uploads: map[string]int{}, failUpload: map[string]error{}}
}

func (p *probe) count(call string) {
	p.mu.Lock()
	p.calls[call]++
	p.mu.Unlock()
}

func (p *probe) moved() (bytes int64, mutations int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range []string{"upload", "download", "mkdir", "delete", "move"} {
		mutations += p.calls[c]
	}
	return p.up + p.down, mutations
}

func (p *probe) Tree(ctx context.Context, etag string) (remote.TreeResult, error) {
	p.mu.Lock()
	extra := p.extraTree
	p.mu.Unlock()
	if len(extra) == 0 {
		return p.Remote.Tree(ctx, etag)
	}
	res, err := p.Remote.Tree(ctx, "")
	res.Entries = append(res.Entries, extra...)
	res.ETag += "+extra"
	return res, err
}

type countingWriter struct {
	w io.Writer
	p *probe
}

func (c countingWriter) Write(b []byte) (int, error) {
	n, err := c.w.Write(b)
	c.p.mu.Lock()
	c.p.down += int64(n)
	c.p.mu.Unlock()
	return n, err
}

type countingReader struct {
	r     io.Reader
	p     *probe
	first func()
}

func (c *countingReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.p.mu.Lock()
	c.p.up += int64(n)
	c.p.mu.Unlock()
	if c.first != nil && n > 0 {
		c.first()
		c.first = nil
	}
	return n, err
}

func (p *probe) Download(ctx context.Context, key string, w io.Writer, progress func(int64)) (tree.Entry, error) {
	p.count("download")
	return p.Remote.Download(ctx, key, countingWriter{w, p}, progress)
}

func (p *probe) Upload(ctx context.Context, key string, mtime int64, r io.Reader, size int64, cond string, progress func(int64)) (tree.Entry, error) {
	p.count("upload")
	p.mu.Lock()
	p.uploads[key]++
	fail, hook := p.failUpload[key], p.onUpload
	p.mu.Unlock()
	if fail != nil {
		return tree.Entry{}, fail
	}
	cr := &countingReader{r: r, p: p}
	if hook != nil {
		cr.first = func() { hook(key) }
	}
	return p.Remote.Upload(ctx, key, mtime, cr, size, cond, progress)
}

func (p *probe) Mkdir(ctx context.Context, key string) error {
	p.count("mkdir")
	return p.Remote.Mkdir(ctx, key)
}

func (p *probe) Delete(ctx context.Context, key, cond string) error {
	p.count("delete")
	return p.Remote.Delete(ctx, key, cond)
}

func (p *probe) Move(ctx context.Context, from, to, cond string) error {
	p.count("move")
	return p.Remote.Move(ctx, from, to, cond)
}

func (p *probe) Close() error { return nil }

func (p *probe) Hash(ctx context.Context, key string) (string, error) {
	p.count("hash")
	return p.Remote.Hash(ctx, key)
}
