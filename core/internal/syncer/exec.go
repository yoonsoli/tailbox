package syncer

import (
	"context"
	"crypto/rand"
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
	"time"

	"tailbox/internal/remote"
	"tailbox/internal/tree"
)

var (
	errChanged    = errors.New("changed since it was scanned")
	errNotEmpty   = errors.New("folder is not empty")
	errNotRegular = errors.New("symlink or special file")
)

type executor struct {
	s    *Syncer
	ctx  context.Context
	rem  remote.Remote
	root *os.Root
	disk map[string]string
	fold bool
}

func isTransfer(k OpKind) bool { return k == Upload || k == Download || k == Adopt }

func (x *executor) run(ops []Op) (done int, failed []error, fatal error) {
	var mu sync.Mutex
	for i := 0; i < len(ops) && fatal == nil; {
		j := i + 1
		for isTransfer(ops[i].Kind) && j < len(ops) && isTransfer(ops[j].Kind) {
			j++
		}
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, op := range ops[i:j] {
			sem <- struct{}{}
			mu.Lock()
			stop := fatal != nil
			mu.Unlock()
			if stop {
				<-sem
				break
			}
			wg.Go(func() {
				defer func() { <-sem }()
				err := x.do(op)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					done++
				case x.ctx.Err() != nil || errors.Is(err, remote.ErrDisconnected) || errors.Is(err, remote.ErrNotInitialized):
					if fatal == nil {
						fatal = cmpErr(context.Cause(x.ctx), err)
					}
					return
				default:
					failed = append(failed, fmt.Errorf("%s: %w", op, err))
				}
				x.s.finished(op, err)
			})
		}
		wg.Wait()
		i = j
	}
	return done, failed, fatal
}

func cmpErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

func (x *executor) do(op Op) error {
	s := x.s
	switch op.Kind {
	case Record:
		s.setBase(op.Path, op.L, op.R)
	case Adopt:
		return x.adopt(op)
	case Upload:
		return x.upload(op)
	case Download:
		return x.download(op)
	case MkdirLocal:
		if err := x.root.MkdirAll(x.diskPath(op.Path), 0o755); err != nil {
			return err
		}
		l, err := x.lstat(op.Path)
		if err != nil {
			return err
		}
		if l == nil || l.Kind != tree.Dir {
			return errChanged
		}
		s.setBase(op.Path, l, op.R)
	case MkdirRemote:
		if err := x.rem.Mkdir(x.ctx, op.Path); err != nil {
			return err
		}
		s.setBase(op.Path, op.L, &tree.Entry{Path: op.Path, Kind: tree.Dir})
	case MoveLocal, ConflictLocal:
		if err := x.moveLocal(op.From, op.Path, op.L); err != nil {
			return err
		}
		if op.Kind == ConflictLocal {
			s.noteConflict(op.Path)
		} else {
			s.moveBase(op.From, op.Path, op.L.Kind == tree.Dir, ptr(entryAt(*op.L, op.Path)), op.R)
		}
	case MoveRemote, ConflictRemote:
		if err := x.rem.Move(x.ctx, op.From, op.Path, tree.Cond(op.R)); err != nil {
			return err
		}
		if op.Kind == ConflictRemote {
			s.noteConflict(op.Path)
		} else {
			s.moveBase(op.From, op.Path, op.R.Kind == tree.Dir, op.L, ptr(entryAt(*op.R, op.Path)))
		}
	case DeleteLocal:
		if err := x.deleteLocal(op.Path, op.L); err != nil {
			return err
		}
		s.setBase(op.Path, nil, nil)
	case DeleteRemote:
		cond := tree.Cond(op.R)
		if op.R.Kind == tree.Dir {
			cond = "emptydir"
		}
		if err := x.rem.Delete(x.ctx, op.Path, cond); err != nil {
			return err
		}
		s.setBase(op.Path, nil, nil)
	default:
		return fmt.Errorf("unknown op %q", op.Kind)
	}
	return nil
}

func (x *executor) diskPath(key string) string {
	if d, ok := x.disk[key]; ok {
		return d
	}
	if i := strings.LastIndexByte(key, '/'); i >= 0 {
		return x.diskPath(key[:i]) + key[i:]
	}
	return key
}

func splitDisk(p string) (dir, name string) {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i], p[i+1:]
	}
	return ".", p
}

// abs is the absolute path of a root-relative disk path.
func (x *executor) abs(disk string) string { return filepath.Join(x.s.cfg.Local, disk) }

func entryOf(key string, fi fs.FileInfo, abs string) (*tree.Entry, error) {
	ino := tree.FileID(fi, abs)
	switch {
	case fi.IsDir():
		return &tree.Entry{Path: key, Kind: tree.Dir, Ino: ino}, nil
	case fi.Mode().IsRegular():
		return &tree.Entry{Path: key, Kind: tree.File, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Ino: ino}, nil
	}
	return nil, errNotRegular
}

func (x *executor) lstat(key string) (*tree.Entry, error) {
	disk := x.diskPath(key)
	fi, err := x.root.Lstat(disk)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return entryOf(key, fi, x.abs(disk))
}

// sameFile reports whether cur is still what the plan saw. Inodes count here
// (unlike tree.Same) because a replaced file with the same size and mtime is a different file.
func sameFile(cur, want *tree.Entry) bool {
	if cur == nil || want == nil {
		return cur == want
	}
	return tree.Same(*cur, *want) && (want.Ino == 0 || cur.Ino == want.Ino)
}

func (x *executor) rename(from, to string, swap bool) error {
	fd, fn := splitDisk(from)
	td, tn := splitDisk(to)
	fdir, err := x.root.Open(fd)
	if err != nil {
		return err
	}
	defer fdir.Close()
	tdir := fdir
	if td != fd {
		if tdir, err = x.root.Open(td); err != nil {
			return err
		}
		defer tdir.Close()
	}
	return renameAt(fdir, fn, tdir, tn, swap)
}

func (x *executor) syncDir(dir string) {
	if d, err := x.root.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

func (x *executor) trash(src, key string) error {
	dst := path.Join(".tailbox/trash", time.Now().Format("2006-01-02"), key)
	if err := x.root.MkdirAll(path.Dir(dst), 0o755); err != nil {
		return err
	}
	ext := path.Ext(dst)
	stem := strings.TrimSuffix(dst, ext)
	for i := 1; i < 1000; i++ {
		d := dst
		if i > 1 {
			d = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		if err := x.rename(src, d, false); !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return fs.ErrExist
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (x *executor) hashLocal(key string) (string, error) {
	f, err := x.root.Open(x.diskPath(key))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (x *executor) moveLocal(from, to string, want *tree.Entry) error {
	cur, err := x.lstat(from)
	if err != nil {
		return err
	}
	if !sameFile(cur, want) {
		return errChanged
	}
	src, dst := x.diskPath(from), x.diskPath(to)
	dstDir, _ := splitDisk(dst)
	if err := x.root.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	if x.fold && strings.EqualFold(src, dst) {
		err = x.root.Rename(src, dst) // case-only: on this volume dst can only be src itself
	} else {
		err = x.rename(src, dst, false)
	}
	if err != nil {
		return err
	}
	moved := map[string]string{}
	for k, d := range x.disk {
		if k == from || strings.HasPrefix(k, from+"/") {
			delete(x.disk, k)
			moved[to+k[len(from):]] = dst + d[len(src):]
		}
	}
	for k, d := range moved {
		x.disk[k] = d
	}
	srcDir, _ := splitDisk(src)
	x.syncDir(srcDir)
	x.syncDir(dstDir)
	return nil
}

func (x *executor) deleteLocal(key string, want *tree.Entry) error {
	cur, err := x.lstat(key)
	if err != nil || cur == nil {
		return err
	}
	disk := x.diskPath(key)
	if want.Kind == tree.File {
		if !sameFile(cur, want) {
			return errChanged
		}
	} else {
		if cur.Kind != tree.Dir {
			return errChanged
		}
		d, err := x.root.Open(disk)
		if err != nil {
			return err
		}
		names, err := d.Readdirnames(-1)
		d.Close()
		if err != nil {
			return err
		}
		for _, n := range names {
			if !tree.Ignored(n) {
				return errNotEmpty
			}
		}
	}
	return x.trash(disk, key)
}

func (x *executor) adopt(op Op) error {
	cur, err := x.lstat(op.Path)
	if err != nil {
		return err
	}
	if !sameFile(cur, op.L) {
		return errChanged
	}
	mt := time.Unix(0, op.R.Mtime)
	if err := x.root.Chtimes(x.diskPath(op.Path), mt, mt); err != nil {
		return err
	}
	l, err := x.lstat(op.Path)
	if err != nil {
		return err
	}
	x.s.setBase(op.Path, l, op.R)
	return nil
}

func (x *executor) upload(op Op) error {
	disk := x.diskPath(op.Path)
	abs := x.abs(disk)
	f, err := x.root.Open(disk)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	cur, err := entryOf(op.Path, fi, abs)
	if err != nil {
		return err
	}
	if !sameFile(cur, op.L) {
		return errChanged
	}
	progress := x.s.startTransfer(op.Path, "up", cur.Size)
	defer x.s.endTransfer(op.Path)
	body := &snapshotReader{f: f, abs: abs, left: cur.Size, want: *cur}
	got, err := x.rem.Upload(x.ctx, op.Path, cur.Mtime, body, cur.Size, tree.Cond(op.R), progress)
	if body.withheld {
		return errChanged
	}
	if err != nil {
		return err
	}
	got.Path = op.Path
	// cur, not a fresh stat: an edit made after the last byte was read must still look changed.
	x.s.setBase(op.Path, cur, &got)
	return nil
}

// snapshotReader yields exactly the scanned size and withholds the final bytes
// if the file changed while it was read, so the server never sees the declared
// size and commits nothing.
type snapshotReader struct {
	f        *os.File
	abs      string
	left     int64
	want     tree.Entry
	withheld bool
}

func (r *snapshotReader) Read(p []byte) (int, error) {
	if r.left <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.left {
		p = p[:r.left]
	}
	n, err := r.f.Read(p)
	r.left -= int64(n)
	if r.left > 0 && err != io.EOF {
		return n, err
	}
	if r.left == 0 {
		if fi, serr := r.f.Stat(); serr == nil {
			if cur, _ := entryOf(r.want.Path, fi, r.abs); sameFile(cur, &r.want) {
				return n, nil
			}
		}
	}
	r.withheld = true
	return 0, errChanged
}

func (x *executor) download(op Op) error {
	key := op.Path
	target := x.diskPath(key)
	dir, name := splitDisk(target)
	if err := x.root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path.Join(dir, "."+name+"."+randHex(6)+".tbpart")
	f, err := x.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		f.Close()
		if !committed {
			x.root.Remove(tmp)
		}
	}()
	progress := x.s.startTransfer(key, "down", op.R.Size)
	defer x.s.endTransfer(key)
	got, err := x.rem.Download(x.ctx, key, f, progress)
	if err != nil {
		return err
	}
	mt := time.Unix(0, got.Mtime)
	if err := x.root.Chtimes(tmp, mt, mt); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	l, _ := entryOf(key, fi, x.abs(tmp))
	x.syncDir(dir)

	cur, err := x.lstat(key)
	if err != nil {
		return err
	}
	if !sameFile(cur, op.L) {
		return errChanged
	}
	if x.s.beforeCommit != nil {
		x.s.beforeCommit(key)
	}
	if err := x.rename(tmp, target, op.L != nil); err != nil {
		return err
	}
	committed = true
	if op.L != nil {
		x.keepSwapped(tmp, key, op.L)
	}
	x.syncDir(dir)
	r := got
	r.Path = key
	if op.R != nil && tree.Same(got, *op.R) {
		r.Ino = op.R.Ino
	}
	x.s.setBase(key, l, &r)
	return nil
}

// keepSwapped trashes the file a download replaced if it is what the plan saw,
// and otherwise keeps it as a conflict copy: an editor saved over it in between.
func (x *executor) keepSwapped(tmp, key string, want *tree.Entry) {
	var old *tree.Entry
	if fi, err := x.root.Lstat(tmp); err == nil {
		old, _ = entryOf(key, fi, x.abs(tmp))
	}
	if sameFile(old, want) {
		if err := x.trash(tmp, key); err != nil {
			x.s.log("warn", fmt.Sprintf("%s: 이전 버전을 휴지통으로 옮기지 못했습니다: %v", key, err))
		}
		return
	}
	c := conflictName(key, x.s.cfg.Hostname, time.Now(), func(c string) bool {
		e, err := x.lstat(c)
		return e != nil || err != nil
	}, nil)
	if err := x.rename(tmp, x.diskPath(c), false); err != nil {
		x.s.log("error", fmt.Sprintf("%s: 덮어쓰기 직전에 저장된 버전이 %s에 남아 있습니다: %v", key, tmp, err))
		return
	}
	x.s.noteConflict(c)
}

func isOurPart(name string) bool {
	stem, ok := strings.CutSuffix(name, ".tbpart")
	i := strings.LastIndexByte(stem, '.')
	if !ok || !strings.HasPrefix(name, ".") || i < 1 || len(stem)-i-1 != 12 {
		return false
	}
	_, err := hex.DecodeString(stem[i+1:])
	return err == nil
}

// sweepParts moves .tbpart files older than a day to the trash. They are
// interrupted downloads, or in a crash right after a swap, the replaced file.
func (x *executor) sweepParts(now time.Time) {
	fs.WalkDir(x.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && p == ".tailbox" {
			return fs.SkipDir
		}
		if d.Type().IsRegular() && isOurPart(d.Name()) {
			if fi, err := d.Info(); err == nil && now.Sub(fi.ModTime()) > 24*time.Hour {
				x.trash(p, p)
			}
		}
		return nil
	})
}
