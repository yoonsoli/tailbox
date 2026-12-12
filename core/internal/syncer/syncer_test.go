package syncer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"tailbox/internal/remote"
	"tailbox/internal/tree"
)

type backend struct {
	name string
	open func(t *testing.T, dir string) remote.Remote
	lag  time.Duration
}

var backends = []backend{
	{"fake", func(t *testing.T, dir string) remote.Remote { return &fakeRemote{root: dir} }, 0},
	{"server", func(t *testing.T, dir string) remote.Remote {
		r, err := remote.Dir(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close() })
		return r
	}, 1100 * time.Millisecond},
}

func eachBackend(t *testing.T, scenario func(t *testing.T, h *harness)) {
	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			scenario(t, newHarness(t, b))
		})
	}
}

type harness struct {
	t                  *testing.T
	b                  backend
	local, rdir, state string
	p                  *probe
	s                  *Syncer
}

func newHarness(t *testing.T, b backend) *harness {
	h := &harness{t: t, b: b, local: t.TempDir(), rdir: t.TempDir(), state: filepath.Join(t.TempDir(), "state.json")}
	h.p = newProbe(b.open(t, h.rdir))
	h.restart()
	return h
}

func (h *harness) restart() {
	p := h.p
	h.s = New(Config{
		Local: h.local, StatePath: h.state, Hostname: "mac",
		Connect: func(context.Context) (remote.Remote, error) { return p, nil },
	})
}

func (h *harness) once() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return h.s.Once(ctx)
}

func (h *harness) sync() {
	h.t.Helper()
	if err := h.once(); err != nil {
		h.t.Fatalf("Once: %v", err)
	}
}

func (h *harness) remoteEdited() { time.Sleep(h.b.lag) }

var clock atomic.Int64

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(1_750_000_000+clock.Add(1), 0)
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func files(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatalf("walk %s: %v", p, err)
		}
		if p == root {
			return nil
		}
		if tree.Ignored(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = norm.NFC.String(filepath.ToSlash(rel))
		if d.IsDir() {
			out[rel] = "/"
			return nil
		}
		b, _ := os.ReadFile(p)
		out[rel] = string(b)
		return nil
	})
	return out
}

func stamp(t *testing.T, root string) string {
	snap, err := tree.Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range snap.Entries.Sorted() {
		fmt.Fprintf(&b, "%s %c %d %d %d\n", e.Path, e.Kind, e.Size, e.Mtime, e.Ino)
	}
	return b.String()
}

func (h *harness) same(want map[string]string) {
	h.t.Helper()
	l, r := files(h.t, h.local), files(h.t, h.rdir)
	if !maps.Equal(l, r) {
		h.t.Fatalf("sides differ:\n local  %v\n remote %v", l, r)
	}
	if want != nil && !maps.Equal(l, want) {
		h.t.Fatalf("synced tree:\n got  %v\n want %v", l, want)
	}
}

func (h *harness) quiet() {
	h.t.Helper()
	lb, rb := stamp(h.t, h.local), stamp(h.t, h.rdir)
	bytes0, muts0 := h.p.moved()
	h.sync()
	bytes1, muts1 := h.p.moved()
	if bytes1 != bytes0 || muts1 != muts0 {
		h.t.Fatalf("a converged cycle moved %d bytes and made %d remote changes", bytes1-bytes0, muts1-muts0)
	}
	if stamp(h.t, h.local) != lb || stamp(h.t, h.rdir) != rb {
		h.t.Fatal("a converged cycle changed files on disk")
	}
}

func TestTwoWayCreateEditDeleteConverge(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "a.txt"), "from mac")
		write(t, filepath.Join(h.local, "docs", "x.txt"), "x")
		write(t, filepath.Join(h.rdir, "b.txt"), "from server")
		os.Mkdir(filepath.Join(h.rdir, "empty"), 0o755)
		h.remoteEdited()
		h.sync()
		h.same(map[string]string{"a.txt": "from mac", "docs": "/", "docs/x.txt": "x", "b.txt": "from server", "empty": "/"})
		h.quiet()

		write(t, filepath.Join(h.local, "a.txt"), "edited on mac")
		write(t, filepath.Join(h.rdir, "b.txt"), "edited on server")
		h.remoteEdited()
		h.sync()
		h.same(map[string]string{"a.txt": "edited on mac", "docs": "/", "docs/x.txt": "x", "b.txt": "edited on server", "empty": "/"})
		h.quiet()

		os.Remove(filepath.Join(h.local, "a.txt"))
		os.Remove(filepath.Join(h.rdir, "b.txt"))
		os.Remove(filepath.Join(h.rdir, "empty"))
		h.remoteEdited()
		h.sync()
		h.same(map[string]string{"docs": "/", "docs/x.txt": "x"})
		h.quiet()

		if !slices.Contains(slices.Collect(maps.Values(files(t, h.s.TrashDir()))), "edited on server") {
			t.Fatalf("a remote delete must leave the local file in the local trash: %v", files(t, h.s.TrashDir()))
		}
		if !slices.Contains(slices.Collect(maps.Values(files(t, filepath.Join(h.rdir, ".tailbox", "trash")))), "edited on mac") {
			t.Fatal("a local delete must leave the remote file in the remote trash")
		}
	})
}

func TestFolderRenameMovesNoBytes(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		want := map[string]string{"proj": "/", "proj/sub": "/", "proj/sub/deep.txt": "deep"}
		for i := range 200 {
			name := fmt.Sprintf("proj/f%03d.txt", i)
			write(t, filepath.Join(h.local, name), "content "+name)
			want[name] = "content " + name
		}
		write(t, filepath.Join(h.local, "proj/sub/deep.txt"), "deep")
		h.sync()
		h.same(want)
		h.quiet()

		renamed := func(to string) map[string]string {
			out := map[string]string{}
			for k, v := range want {
				out[to+strings.TrimPrefix(k, "proj")] = v
			}
			return out
		}
		bytes0, _ := h.p.moved()
		moves0 := h.p.calls["move"]
		if err := os.Rename(filepath.Join(h.local, "proj"), filepath.Join(h.local, "proj2")); err != nil {
			t.Fatal(err)
		}
		h.sync()
		h.same(renamed("proj2"))
		if b, _ := h.p.moved(); b != bytes0 || h.p.calls["move"] != moves0+1 {
			t.Fatalf("local folder rename: %d bytes moved and %d moves, want 0 bytes and 1 move", b-bytes0, h.p.calls["move"]-moves0)
		}
		h.quiet()

		inoBefore := stamp(t, filepath.Join(h.local, "proj2"))
		if err := os.Rename(filepath.Join(h.rdir, "proj2"), filepath.Join(h.rdir, "proj3")); err != nil {
			t.Fatal(err)
		}
		h.remoteEdited()
		h.sync()
		h.same(renamed("proj3"))
		if b, _ := h.p.moved(); b != bytes0 {
			t.Fatalf("remote folder rename moved %d bytes, want 0", b-bytes0)
		}
		if stamp(t, filepath.Join(h.local, "proj3")) != inoBefore {
			t.Fatal("remote folder rename must rename the local folder, not rewrite its files")
		}
		h.quiet()
	})
}

func TestNFDKoreanNameSyncsWithoutDuplicates(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		dirNFD, fileNFD := norm.NFD.String("보고서"), norm.NFD.String("한글 문서.txt")
		write(t, filepath.Join(h.local, dirNFD, fileNFD), "v1")
		h.sync()
		h.same(map[string]string{"보고서": "/", "보고서/한글 문서.txt": "v1"})
		if names := dirNames(t, h.rdir); !slices.Equal(names, []string{"보고서"}) {
			t.Fatalf("remote folder names = %q, want one NFC name", names)
		}
		if names := dirNames(t, filepath.Join(h.rdir, "보고서")); !slices.Equal(names, []string{"한글 문서.txt"}) {
			t.Fatalf("remote file names = %q, want one NFC name", names)
		}

		write(t, filepath.Join(h.rdir, "보고서", "한글 문서.txt"), "v2 from server")
		h.remoteEdited()
		h.sync()
		h.same(map[string]string{"보고서": "/", "보고서/한글 문서.txt": "v2 from server"})
		if names := dirNames(t, h.local); !slices.Equal(names, []string{dirNFD}) {
			t.Fatalf("local folder names = %q, want the original NFD name only", names)
		}
		if names := dirNames(t, filepath.Join(h.local, dirNFD)); !slices.Equal(names, []string{fileNFD}) {
			t.Fatalf("local file names = %q, want the original NFD name only", names)
		}
		h.quiet()
	})
}

func dirNames(t *testing.T, dir string) []string {
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range des {
		if !tree.Ignored(d.Name()) {
			out = append(out, d.Name())
		}
	}
	return out
}

func TestDeletedFolderKeepsFileThatLandedRemotely(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "F", "a.txt"), "a")
		write(t, filepath.Join(h.local, "F", "b.txt"), "b")
		h.sync()

		os.RemoveAll(filepath.Join(h.local, "F"))
		write(t, filepath.Join(h.rdir, "F", "new.txt"), "landed meanwhile")
		h.remoteEdited()
		h.sync()
		h.same(map[string]string{"F": "/", "F/new.txt": "landed meanwhile"})
		h.quiet()
	})
}

func TestSaveBetweenDownloadAndCommitIsKeptAsConflictCopy(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		doc := filepath.Join(h.local, "doc.txt")
		write(t, doc, "v1")
		h.sync()

		write(t, filepath.Join(h.rdir, "doc.txt"), "server v2")
		h.remoteEdited()
		h.s.beforeCommit = func(key string) {
			if key == "doc.txt" {
				write(t, filepath.Join(h.local, ".doc.txt.sb-1234"), "editor v3")
				os.Rename(filepath.Join(h.local, ".doc.txt.sb-1234"), doc)
			}
		}
		h.sync()
		h.s.beforeCommit = nil

		got := files(t, h.local)
		copyName := "doc (conflict mac "
		var copies []string
		for k, v := range got {
			if strings.HasPrefix(k, copyName) && v == "editor v3" {
				copies = append(copies, k)
			}
		}
		if got["doc.txt"] != "server v2" || len(copies) != 1 {
			t.Fatalf("want the download at doc.txt and the editor's save as one conflict copy, got %v", got)
		}
		if st := h.s.Status(); !slices.Contains(st.Conflicts, copies[0]) {
			t.Fatalf("Status.Conflicts = %v, want %q", st.Conflicts, copies[0])
		}
		h.sync()
		h.same(map[string]string{"doc.txt": "server v2", copies[0]: "editor v3"})
		h.quiet()
	})
}

func TestMassDeleteGuard(t *testing.T) {
	setup := func(t *testing.T, h *harness) map[string]string {
		all := map[string]string{}
		for i := range 100 {
			name := fmt.Sprintf("f%03d.txt", i)
			write(t, filepath.Join(h.local, name), name)
			all[name] = name
		}
		h.sync()
		for i := range 60 {
			os.Remove(filepath.Join(h.local, fmt.Sprintf("f%03d.txt", i)))
		}
		write(t, filepath.Join(h.local, "new.txt"), "new")
		all["new.txt"] = "new"
		if err := h.once(); !errors.Is(err, ErrNeedsAttention) {
			t.Fatalf("60 of 100 deletes must be held, Once = %v", err)
		}
		if got := files(t, h.rdir); !maps.Equal(got, all) {
			t.Fatalf("held deletes ran, or other work did not: remote %d files", len(got))
		}
		h.held(60)
		h.restart()
		h.held(60)
		if err := h.once(); !errors.Is(err, ErrNeedsAttention) {
			t.Fatalf("a restart must ask again, Once = %v", err)
		}
		h.held(60)
		return all
	}
	t.Run("accept", func(t *testing.T) {
		eachBackend(t, func(t *testing.T, h *harness) {
			all := setup(t, h)
			h.s.ConfirmDeletes(true)
			h.sync()
			for i := range 60 {
				delete(all, fmt.Sprintf("f%03d.txt", i))
			}
			h.same(all)
			if st := h.s.Status(); st.PendingDeletes != nil || st.Attention != nil || st.State != Idle {
				t.Fatalf("after accept: %+v", st)
			}
			h.quiet()
		})
	})
	t.Run("reject", func(t *testing.T) {
		eachBackend(t, func(t *testing.T, h *harness) {
			all := setup(t, h)
			h.s.ConfirmDeletes(false)
			h.sync()
			h.same(all)
			if st := h.s.Status(); st.PendingDeletes != nil || st.State != Idle {
				t.Fatalf("after reject: %+v", st)
			}
			h.quiet()
		})
	})
}

func (h *harness) held(n int) {
	h.t.Helper()
	st := h.s.Status()
	if st.State != NeedsAttention || st.Attention == nil || st.Attention.Kind != "deletes" ||
		st.PendingDeletes == nil || *st.PendingDeletes != (PendingDeletes{Side: "remote", Count: n}) {
		h.t.Fatalf("want %d remote deletes held, Status = %+v", n, st)
	}
}

func TestCrashBeforeBaseSaveConvergesWithoutMovingBytes(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "a.txt"), "a")
		write(t, filepath.Join(h.local, "gone.txt"), "gone")
		write(t, filepath.Join(h.rdir, "b.txt"), "b")
		h.remoteEdited()
		h.sync()

		write(t, filepath.Join(h.local, "a.txt"), "a v2")
		write(t, filepath.Join(h.rdir, "b.txt"), "b v2")
		write(t, filepath.Join(h.rdir, "dir", "c.txt"), "c")
		os.Remove(filepath.Join(h.local, "gone.txt"))
		h.remoteEdited()
		behind, err := os.ReadFile(h.state)
		if err != nil {
			t.Fatal(err)
		}
		h.sync()
		want := map[string]string{"a.txt": "a v2", "b.txt": "b v2", "dir": "/", "dir/c.txt": "c"}
		h.same(want)

		if err := os.WriteFile(h.state, behind, 0o600); err != nil {
			t.Fatal(err)
		}
		h.restart()
		lb, rb := stamp(t, h.local), stamp(t, h.rdir)
		bytes0, muts0 := h.p.moved()
		h.sync()
		if b, m := h.p.moved(); b != bytes0 || m != muts0 {
			t.Fatalf("recovery moved %d bytes and made %d remote changes, want none", b-bytes0, m-muts0)
		}
		if stamp(t, h.local) != lb || stamp(t, h.rdir) != rb {
			t.Fatal("recovery changed files on disk")
		}
		h.same(want)
		h.quiet()
	})
}

func TestRemoteRootChangeNeedsAttention(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "mine.txt"), "mine")
		h.sync()

		other := t.TempDir()
		write(t, filepath.Join(other, "theirs.txt"), "theirs")
		otherRemote := h.b.open(t, other)
		otherRemote.Init(context.Background())
		h.p = newProbe(otherRemote)
		h.restart()
		write(t, filepath.Join(h.local, "mine.txt"), "edited")
		if err := h.once(); !errors.Is(err, ErrNeedsAttention) {
			t.Fatalf("Once = %v, want ErrNeedsAttention", err)
		}
		if st := h.s.Status(); st.State != NeedsAttention || st.Attention == nil || st.Attention.Kind != "remote_changed" {
			t.Fatalf("Status = %+v", st)
		}
		if b, m := h.p.moved(); b != 0 || m != 0 {
			t.Fatalf("a changed remote root moved %d bytes and made %d changes", b, m)
		}
		if got := files(t, other); !maps.Equal(got, map[string]string{"theirs.txt": "theirs"}) {
			t.Fatalf("the other folder changed: %v", got)
		}

		h.s.Reset()
		h.sync()
		h.rdir = other
		h.same(map[string]string{"mine.txt": "edited", "theirs.txt": "theirs"})
		if st := h.s.Status(); st.State != Idle || st.Attention != nil {
			t.Fatalf("after reset: %+v", st)
		}
		h.quiet()
	})
}

func TestLocalRootReplacedNeedsAttention(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "a.txt"), "a")
		write(t, filepath.Join(h.local, "d", "b.txt"), "b")
		h.sync()

		if err := os.Rename(h.local, h.local+".old"); err != nil {
			t.Fatal(err)
		}
		os.Mkdir(h.local, 0o755)
		bytes0, muts0 := h.p.moved()
		if err := h.once(); !errors.Is(err, ErrNeedsAttention) {
			t.Fatalf("Once = %v, want ErrNeedsAttention", err)
		}
		if st := h.s.Status(); st.Attention == nil || st.Attention.Kind != "local_changed" {
			t.Fatalf("Status = %+v", st)
		}
		if b, m := h.p.moved(); b != bytes0 || m != muts0 {
			t.Fatal("a replaced local root must not touch the remote")
		}
		if got := files(t, h.rdir); len(got) != 3 {
			t.Fatalf("remote lost files: %v", got)
		}

		os.Remove(h.local)
		if err := h.once(); err == nil {
			t.Fatal("a missing local root must be an error")
		}
		if b, m := h.p.moved(); b != bytes0 || m != muts0 {
			t.Fatal("a missing local root must not touch the remote")
		}
	})
}

func TestRemoteNotInitializedNeedsAttentionUntilReset(t *testing.T) {
	h := newHarness(t, backends[0])
	write(t, filepath.Join(h.local, "a.txt"), "a")
	h.sync()
	os.Remove(filepath.Join(h.rdir, ".tailbox", "id"))
	write(t, filepath.Join(h.local, "b.txt"), "b")
	if err := h.once(); !errors.Is(err, ErrNeedsAttention) {
		t.Fatalf("Once = %v", err)
	}
	if st := h.s.Status(); st.Attention == nil || st.Attention.Kind != "not_initialized" {
		t.Fatalf("Status = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(h.rdir, ".tailbox", "id")); err == nil {
		t.Fatal("an existing drive must never initialize the remote on its own")
	}
	h.s.Reset()
	h.sync()
	h.same(map[string]string{"a.txt": "a", "b.txt": "b"})
}

func TestUnreadableLocalDirNeverDeletesRemote(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads through chmod 0")
	}
	if runtime.GOOS == "windows" {
		t.Skip("chmod 0 cannot make a folder unreadable on Windows; only an ACL can")
	}
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "locked", "a.txt"), "a")
		write(t, filepath.Join(h.local, "locked", "sub", "b.txt"), "b")
		write(t, filepath.Join(h.local, "ok.txt"), "ok")
		h.sync()
		locked := filepath.Join(h.local, "locked")
		os.Chmod(locked, 0)
		t.Cleanup(func() { os.Chmod(locked, 0o755) })

		write(t, filepath.Join(h.rdir, "locked", "a.txt"), "edited on server")
		h.remoteEdited()
		_, muts0 := h.p.moved()
		h.sync()
		if _, m := h.p.moved(); m != muts0 {
			t.Fatalf("an unreadable local folder caused %d remote changes", m-muts0)
		}
		want := map[string]string{"locked": "/", "locked/a.txt": "edited on server", "locked/sub": "/", "locked/sub/b.txt": "b", "ok.txt": "ok"}
		if got := files(t, h.rdir); !maps.Equal(got, want) {
			t.Fatalf("remote = %v", got)
		}
		if st := h.s.Status(); !slices.Contains(st.Skipped, "locked") {
			t.Fatalf("Status.Skipped = %v, want it to list locked", st.Skipped)
		}
	})
}

func TestUploadOfFileChangingDuringTransferIsNotCommitted(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		big := filepath.Join(h.local, "big.bin")
		write(t, big, strings.Repeat("a", 4<<20))
		h.p.onUpload = func(key string) {
			f, _ := os.OpenFile(big, os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString("appended while sending")
			f.Close()
			mt := time.Unix(1_750_000_000+clock.Add(1), 0)
			os.Chtimes(big, mt, mt)
		}
		if err := h.once(); err == nil {
			t.Fatal("an upload of a file that changed while it was read must fail")
		}
		h.p.onUpload = nil
		if got := files(t, h.rdir); len(got) != 0 {
			t.Fatalf("a torn upload was committed: remote has %d entries", len(got))
		}
		h.sync()
		h.same(map[string]string{"big.bin": strings.Repeat("a", 4<<20) + "appended while sending"})
		h.quiet()
	})
}

func TestFailingPathBacksOffAndShowsInStatus(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "bad.txt"), "bad")
		write(t, filepath.Join(h.local, "good.txt"), "good")
		h.p.failUpload["bad.txt"] = errors.New("disk full")
		for i := range 3 {
			if err := h.once(); err == nil {
				t.Fatalf("cycle %d: want the failing upload reported", i+1)
			}
		}
		if got := files(t, h.rdir); !maps.Equal(got, map[string]string{"good.txt": "good"}) {
			t.Fatalf("other work must go on: remote %v", got)
		}
		st := h.s.Status()
		if len(st.Failures) != 1 || st.Failures[0].Path != "bad.txt" || !strings.Contains(st.Failures[0].Error, "disk full") ||
			time.Until(st.Failures[0].RetryAt) < 50*time.Second {
			t.Fatalf("Status.Failures = %+v", st.Failures)
		}
		h.sync()
		if n := h.p.uploads["bad.txt"]; n != 3 {
			t.Fatalf("a path in backoff was tried again: %d attempts", n)
		}
	})
}

func TestCaseFoldCollisionsAreSkipped(t *testing.T) {
	h := newHarness(t, backends[0])
	if !caseInsensitiveDir(t, h.local) {
		t.Skip("local volume is case-sensitive")
	}
	write(t, filepath.Join(h.rdir, "a.txt"), "lower")
	h.p.extraTree = []tree.Entry{{Path: "A.txt", Kind: tree.File, Size: 5, Mtime: time.Unix(1_700_000_000, 0).UnixNano(), Ino: 99}}
	write(t, filepath.Join(h.rdir, "ok.txt"), "ok")
	h.sync()
	if got := files(t, h.local); !maps.Equal(got, map[string]string{"ok.txt": "ok"}) {
		t.Fatalf("names that collide on this Mac must not be synced: %v", got)
	}
	if st := h.s.Status(); !slices.Contains(st.Skipped, "a.txt") || !slices.Contains(st.Skipped, "A.txt") {
		t.Fatalf("Status.Skipped = %v", st.Skipped)
	}
}

func TestNamesThisComputerCannotStoreAreSkipped(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses names such as 12:30:00.log")
	}
	h := newHarness(t, backends[0])
	write(t, filepath.Join(h.rdir, "logs", "ok.log"), "kept")
	write(t, filepath.Join(h.rdir, "a.txt"), "the real a.txt")
	mt := time.Unix(1_700_000_000, 0).UnixNano()
	h.p.extraTree = []tree.Entry{
		{Path: "logs/12:30:00.log", Kind: tree.File, Size: 3, Mtime: mt},
		{Path: "a.txt.", Kind: tree.File, Size: 5, Mtime: mt}, // Windows would write this to a.txt
		{Path: "CON", Kind: tree.Dir},
		{Path: "CON/inside.txt", Kind: tree.File, Size: 1, Mtime: mt},
	}
	h.sync()
	if got := files(t, h.local); !maps.Equal(got, map[string]string{"logs": "/", "logs/ok.log": "kept", "a.txt": "the real a.txt"}) {
		t.Fatalf("names Windows cannot store must be skipped, never aliased: local %v", got)
	}
	st := h.s.Status()
	for _, p := range []string{"logs/12:30:00.log", "a.txt.", "CON"} {
		if !slices.Contains(st.Skipped, p) {
			t.Errorf("Status.Skipped = %v, want %q", st.Skipped, p)
		}
	}
	if st.State != Idle || len(st.Failures) != 0 {
		t.Fatalf("a skipped name must not turn the drive red: %+v", st)
	}

	os.RemoveAll(filepath.Join(h.local, "logs"))
	h.sync()
	if got := files(t, h.rdir); got["logs"] != "/" || h.p.calls["delete"] != 1 {
		t.Fatalf("deleting the local folder must delete only what it showed, and keep the server folder that still holds 12:30:00.log: remote %v, %d deletes", got, h.p.calls["delete"])
	}
	h.quiet()
}

func caseInsensitiveDir(t *testing.T, dir string) bool {
	p := filepath.Join(dir, "Probe")
	os.WriteFile(p, nil, 0o644)
	defer os.Remove(p)
	_, err := os.Stat(filepath.Join(dir, "probe"))
	return err == nil
}

func TestSettlingFileWaits(t *testing.T) {
	h := newHarness(t, backends[0])
	p := filepath.Join(h.local, "log.txt")
	os.WriteFile(p, []byte("still being written"), 0o644)
	h.sync()
	if got := files(t, h.rdir); len(got) != 0 {
		t.Fatalf("a file modified under 2 s ago must wait: %v", got)
	}
	old := time.Now().Add(-time.Minute)
	os.Chtimes(p, old, old)
	h.sync()
	h.same(map[string]string{"log.txt": "still being written"})
}

func TestFirstSyncAdoptsIdenticalCopies(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "same.txt"), "identical")
		write(t, filepath.Join(h.rdir, "same.txt"), "identical")
		write(t, filepath.Join(h.local, "diff.txt"), "mine!")
		write(t, filepath.Join(h.rdir, "diff.txt"), "yours")
		h.remoteEdited()
		h.sync()
		got := files(t, h.local)
		if got["same.txt"] != "identical" || got["diff.txt"] != "yours" || len(got) != 3 {
			t.Fatalf("local = %v", got)
		}
		if h.p.calls["download"] != 1 || h.p.calls["upload"] != 1 {
			t.Fatalf("identical copies must not move: %v", h.p.calls)
		}
		h.sync()
		h.same(nil)
		h.quiet()
	})
}

func TestRunPausesAndResumes(t *testing.T) {
	h := newHarness(t, backends[0])
	h.s.cfg.LocalRescan = 50 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { h.s.Run(ctx); close(done) }()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s; status %+v", what, h.s.Status())
			}
		}
	}
	write(t, filepath.Join(h.local, "a.txt"), "a")
	h.s.Kick()
	waitFor("a.txt to upload", func() bool { return files(t, h.rdir)["a.txt"] == "a" })
	waitFor("idle", func() bool { return h.s.Status().State == Idle })

	h.s.SetPaused(true)
	if st := h.s.Status(); st.State != Paused {
		t.Fatalf("Status = %+v", st)
	}
	write(t, filepath.Join(h.local, "b.txt"), "b")
	h.s.Kick()
	time.Sleep(300 * time.Millisecond)
	if _, ok := files(t, h.rdir)["b.txt"]; ok {
		t.Fatal("a paused drive synced")
	}
	h.s.SetPaused(false)
	waitFor("b.txt after resume", func() bool { return files(t, h.rdir)["b.txt"] == "b" })

	write(t, filepath.Join(h.rdir, "c.txt"), "c")
	waitFor("a remote change to arrive without a kick", func() bool { return files(t, h.local)["c.txt"] == "c" })
	cancel()
	<-done
}

func TestTrashDir(t *testing.T) {
	s := New(Config{Local: filepath.FromSlash("/x/y")})
	if s.TrashDir() != filepath.FromSlash("/x/y/.tailbox/trash") {
		t.Fatal(s.TrashDir())
	}
}

func TestKindChangesConverge(t *testing.T) {
	eachBackend(t, func(t *testing.T, h *harness) {
		write(t, filepath.Join(h.local, "was-file"), "file")
		write(t, filepath.Join(h.local, "was-dir", "c.txt"), "child")
		write(t, filepath.Join(h.local, "clash"), "a file on the mac")
		write(t, filepath.Join(h.rdir, "clash", "inside.txt"), "a folder on the server")
		h.remoteEdited()
		h.sync()
		got := files(t, h.local)
		if got["clash"] != "/" || got["clash/inside.txt"] != "a folder on the server" || len(got) != 6 {
			t.Fatalf("file vs folder on first sync: the folder wins and the file is kept, got %v", got)
		}
		h.sync()
		h.same(nil)

		os.Remove(filepath.Join(h.local, "was-file"))
		write(t, filepath.Join(h.local, "was-file", "now-inside.txt"), "dir now")
		os.RemoveAll(filepath.Join(h.rdir, "was-dir"))
		write(t, filepath.Join(h.rdir, "was-dir"), "file now")
		h.remoteEdited()
		h.sync()
		h.sync()
		got = files(t, h.local)
		if got["was-file"] != "/" || got["was-file/now-inside.txt"] != "dir now" || got["was-dir"] != "file now" {
			t.Fatalf("kind changes did not carry over: %v", got)
		}
		h.same(nil)
		h.quiet()
	})
}

func TestOrphanedPartsGoToTrash(t *testing.T) {
	h := newHarness(t, backends[0])
	old := time.Now().Add(-48 * time.Hour)
	ours := filepath.Join(h.local, "d", ".report.pdf.0123456789ab.tbpart")
	theirs := filepath.Join(h.local, "notes.tbpart")
	for _, p := range []string{ours, theirs} {
		write(t, p, "partial")
		os.Chtimes(p, old, old)
	}
	h.sync()
	if _, err := os.Stat(ours); err == nil {
		t.Fatal("an orphaned download older than a day must leave the folder")
	}
	trashed := filepath.Join(h.s.TrashDir(), time.Now().Format("2006-01-02"), "d", ".report.pdf.0123456789ab.tbpart")
	if b, err := os.ReadFile(trashed); err != nil || string(b) != "partial" {
		t.Fatalf("an orphaned download must go to the trash, never be deleted: %v", err)
	}
	if _, err := os.Stat(theirs); err != nil {
		t.Fatal("a user's own *.tbpart file must be left alone")
	}
}

func TestFreshFileReachesRemoteSoonAfterKick(t *testing.T) {
	h := newHarness(t, backends[0])
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { h.s.Run(ctx); close(done) }()
	for h.s.Status().State != Idle {
		time.Sleep(10 * time.Millisecond)
	}
	os.WriteFile(filepath.Join(h.local, "fresh.txt"), []byte("just saved"), 0o644)
	kicked := time.Now()
	h.s.Kick()
	for files(t, h.rdir)["fresh.txt"] != "just saved" {
		if time.Since(kicked) > 3*time.Second {
			t.Fatalf("a fresh file still had not reached the remote %v after the kick", time.Since(kicked))
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("fresh file reached the remote %v after the kick", time.Since(kicked).Round(time.Millisecond))
	cancel()
	<-done
}
