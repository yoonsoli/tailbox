package tree

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/text/unicode/norm"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{"": "", "/": "", "a/b": "a/b", "/a//b/": "", "a/./b": "", "a/../b": "", "a/.DS_Store": "", "a\\b": "a/b"} {
		got, err := Clean(in)
		if want == "" && in != "" && in != "/" {
			if err == nil {
				t.Errorf("Clean(%q) = %q, want error", in, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	nfd := norm.NFD.String("한글.txt")
	if got, _ := Clean(nfd); got != "한글.txt" {
		t.Errorf("Clean did not NFC-normalize: %q", got)
	}
}

func TestSameAndCond(t *testing.T) {
	a := Entry{Kind: File, Size: 3, Mtime: 1_700_000_000_123_456_789}
	b := a
	b.Mtime = 1_700_000_000_123_456_000
	if !Same(a, b) {
		t.Error("sub-microsecond mtime difference must compare equal")
	}
	b.Size = 4
	if Same(a, b) {
		t.Error("size change must differ")
	}
	if !Matches(Cond(&a), &a) || Matches(Cond(&a), &b) || !Matches("absent", nil) || Matches("absent", &a) {
		t.Error("Cond/Matches round trip broken")
	}
}

func TestScanNFDAndUnreadable(t *testing.T) {
	root := t.TempDir()
	nfd := norm.NFD.String("보고서")
	os.MkdirAll(filepath.Join(root, nfd, "sub"), 0o755)
	os.WriteFile(filepath.Join(root, nfd, "sub", "x.txt"), []byte("hi"), 0o644)
	os.WriteFile(filepath.Join(root, ".DS_Store"), nil, 0o644)
	os.MkdirAll(filepath.Join(root, "locked"), 0o755)
	os.WriteFile(filepath.Join(root, "locked", "secret"), nil, 0o644)
	os.Chmod(filepath.Join(root, "locked"), 0)
	defer os.Chmod(filepath.Join(root, "locked"), 0o755)

	s, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := s.Entries["보고서/sub/x.txt"]; !ok || e.Size != 2 {
		t.Fatalf("NFC key missing: %v", s.Entries)
	}
	if s.OnDisk("보고서/sub/x.txt") != nfd+"/sub/x.txt" {
		t.Errorf("on-disk path lost: %q", s.OnDisk("보고서/sub/x.txt"))
	}
	if _, ok := s.Entries[".DS_Store"]; ok {
		t.Error(".DS_Store must be ignored")
	}
	// root reads through chmod 0, and on Windows chmod 0 only sets the read-only flag.
	if os.Geteuid() != 0 && runtime.GOOS != "windows" && s.Known("locked/secret") {
		t.Error("children of unreadable dirs must be unknown")
	}
	os.Symlink("/etc", filepath.Join(root, "link"))
	os.WriteFile(filepath.Join(root, norm.NFD.String("가.txt")), []byte("1"), 0o644)
	os.WriteFile(filepath.Join(root, "가.txt"), []byte("2"), 0o644)
	s, _ = Scan(root)
	if s.Known("link") {
		t.Errorf("symlinks must be opaque: %v", s.Opaque)
	}
	// APFS treats NFC and NFD names as one file; only ext4-like filesystems can collide.
	if des, _ := os.ReadDir(root); countPrefix(des, "가") == 2 {
		t.Log("filesystem kept NFC and NFD names apart; checking collision handling")
		if s.Known("가.txt") {
			t.Errorf("NFC collisions must be opaque: %v", s.Opaque)
		}
		if _, ok := s.Entries["가.txt"]; ok {
			t.Error("colliding names must not be synced")
		}
	}
	if s.RootIno == 0 || s.Entries["보고서"].Ino == 0 {
		t.Error("inodes missing")
	}
	if got := FoldCollisions(Tree{"A.txt": {}, "a.txt": {}, "b": {}}); len(got) != 2 {
		t.Errorf("FoldCollisions = %v", got)
	}
	if _, err := Scan(filepath.Join(root, "missing")); err == nil {
		t.Error("missing root must be an error")
	}
}

func countPrefix(des []os.DirEntry, prefix string) int {
	n := 0
	for _, d := range des {
		if norm.NFC.String(d.Name()) == prefix+".txt" {
			n++
		}
	}
	return n
}
