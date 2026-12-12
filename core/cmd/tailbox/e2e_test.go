package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"tailbox/internal/tree"
)

// TestCLIEndToEnd drives the real binary: `tailbox serve` on one folder and
// `tailbox sync --once` on another. TAILBOX_E2E_BIN names a release build to
// test; without it the test builds one.
func TestCLIEndToEnd(t *testing.T) {
	bin := os.Getenv("TAILBOX_E2E_BIN")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "tailbox")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
	}
	server, local := t.TempDir(), t.TempDir()
	env := append(os.Environ(), "TAILBOX_TOKEN=e2e-token", "TAILBOX_CONFIG_DIR="+t.TempDir())

	srv := exec.Command(bin, "serve", "--port", "0", server)
	srv.Env = env
	errPipe, _ := srv.StderrPipe()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Process.Kill(); srv.Wait() })
	lines := bufio.NewScanner(errPipe)
	addr := ""
	for addr == "" && lines.Scan() {
		if _, a, ok := strings.Cut(lines.Text(), " on "); ok && strings.HasPrefix(lines.Text(), "serving ") {
			addr = a
		}
	}
	if addr == "" {
		t.Fatal("tailbox serve never said where it listens")
	}
	go func() {
		for lines.Scan() {
		}
	}()

	opLine := regexp.MustCompile(`^\S+ (upload|download|mkdir_\w+|move_\w+|conflict_\w+|delete_\w+|adopt) `)
	sync := func(step string) []string {
		t.Helper()
		cmd := exec.Command(bin, "sync", local, "http://"+addr, "--once")
		cmd.Env = env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var ops []string
		for _, l := range strings.Split(stderr.String(), "\n") {
			if opLine.MatchString(l) {
				ops = append(ops, l[strings.IndexByte(l, ' ')+1:])
			}
		}
		t.Logf("%s: %q", step, ops)
		if err != nil {
			t.Fatalf("%s: tailbox sync: %v\n%s", step, err, stderr.String())
		}
		return ops
	}
	clock := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)
	put := func(p string, data []byte) {
		t.Helper()
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Minute) // in the past, so neither side waits for it to settle
		os.Chtimes(p, clock, clock)
	}
	serverEdited := func() { time.Sleep(1100 * time.Millisecond) } // past the server's 1 s tree cache
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	stat := func(p string) fs.FileInfo {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi
	}
	// Read now: os.SameFile on Windows looks the ID up by the old path, which a rename removes.
	id := func(p string) uint64 { return tree.FileID(stat(p), p) }
	big := make([]byte, 24<<20)
	rand.Read(big)

	put(filepath.Join(server, "from-server.txt"), []byte("made on the server"))
	put(filepath.Join(server, "both.txt"), []byte("v1"))
	put(filepath.Join(local, "from-local.txt"), []byte("made here"))
	put(filepath.Join(local, "docs", "big.bin"), big)
	sync("first sync")
	want := map[string]string{"from-server.txt": "made on the server", "both.txt": "v1", "from-local.txt": "made here", "docs": "/", "docs/big.bin": string(big)}
	if l, s := contents(t, local), contents(t, server); !maps.Equal(l, want) || !maps.Equal(s, want) {
		t.Fatalf("files did not arrive both ways:\n local  %v\n server %v", keys(l), keys(s))
	}

	before := listing(t, local) + listing(t, server)
	if ops := sync("second sync"); len(ops) != 0 || listing(t, local)+listing(t, server) != before {
		t.Fatalf("a second sync must change nothing, ran %q", ops)
	}

	onServer := id(filepath.Join(server, "docs", "big.bin"))
	os.Rename(filepath.Join(local, "docs", "big.bin"), filepath.Join(local, "docs", "big-renamed.bin"))
	ops := sync("local rename")
	if !equal(ops, "move_remote docs/big.bin -> docs/big-renamed.bin") || onServer == 0 || id(filepath.Join(server, "docs", "big-renamed.bin")) != onServer {
		t.Fatalf("a local rename must reach the server as a rename of the same file, ran %q", ops)
	}

	here := id(filepath.Join(local, "from-server.txt"))
	os.Rename(filepath.Join(server, "from-server.txt"), filepath.Join(server, "renamed-on-server.txt"))
	serverEdited()
	ops = sync("server rename")
	if !equal(ops, "move_local from-server.txt -> renamed-on-server.txt") || here == 0 || id(filepath.Join(local, "renamed-on-server.txt")) != here {
		t.Fatalf("a server rename must rename the local file, ran %q", ops)
	}

	put(filepath.Join(server, "from-local.txt"), []byte("edited on the server"))
	serverEdited()
	ops = sync("server edit")
	day := time.Now().Format("2006-01-02")
	if !equal(ops, "download from-local.txt") || read(filepath.Join(local, "from-local.txt")) != "edited on the server" ||
		read(filepath.Join(local, ".tailbox", "trash", day, "from-local.txt")) != "made here" {
		t.Fatalf("a server edit must replace the local file and keep the old one in the local trash, ran %q", ops)
	}

	os.Remove(filepath.Join(local, "docs", "big-renamed.bin"))
	ops = sync("local delete")
	if !equal(ops, "delete_remote docs/big-renamed.bin") || stat(filepath.Join(server, ".tailbox", "trash", day, "docs", "big-renamed.bin")).Size() != int64(len(big)) {
		t.Fatalf("a local delete must move the server file to .tailbox/trash, ran %q", ops)
	}

	put(filepath.Join(local, "both.txt"), []byte("edited here"))
	put(filepath.Join(server, "both.txt"), []byte("edited on the server"))
	serverEdited()
	ops = sync("edit on both sides")
	copies, _ := filepath.Glob(filepath.Join(server, "both (conflict *).txt"))
	if len(copies) != 1 || read(copies[0]) != "edited here" || read(filepath.Join(local, "both.txt")) != "edited on the server" ||
		read(filepath.Join(local, filepath.Base(copies[0]))) != "edited here" {
		t.Fatalf("an edit on both sides must keep the local edit as a conflict copy on both sides, ran %q, copies %q", ops, copies)
	}
	if ops := sync("settled"); len(ops) != 0 {
		t.Fatalf("after the conflict a sync must change nothing, ran %q", ops)
	}
}

func equal(ops []string, want ...string) bool {
	return strings.Join(ops, "\n") == strings.Join(want, "\n")
}

// contents maps each synced path under root to its content, "/" for folders.
func contents(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(root, p)
		switch rel = filepath.ToSlash(rel); {
		case rel == ".":
		case d.Name() == ".tailbox":
			return fs.SkipDir
		case d.IsDir():
			out[rel] = "/"
		default:
			b, _ := os.ReadFile(p)
			out[rel] = string(b)
		}
		return nil
	})
	return out
}

// listing is every file under root with its size and mtime, .tailbox included.
func listing(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		if fi, _ := d.Info(); !d.IsDir() {
			fmt.Fprintln(&b, p, fi.Size(), fi.ModTime().UnixNano())
		}
		return nil
	})
	return b.String()
}

func keys(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }
