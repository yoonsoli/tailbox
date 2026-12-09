// Package tree holds the shared model of a synced folder: entries, comparison,
// ignore rules, path normalization, and the directory scanner used by both the
// drive server and the sync engine.
package tree

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/text/unicode/norm"
)

type Kind byte

const (
	File Kind = 'f'
	Dir  Kind = 'd'
)

func (k Kind) MarshalJSON() ([]byte, error) { return json.Marshal(string(k)) }

func (k *Kind) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	switch s {
	case "f":
		*k = File
	case "d":
		*k = Dir
	default:
		return fmt.Errorf("unknown kind %q", s)
	}
	return nil
}

// Entry is one path's state on one side. Path is relative, '/'-separated, NFC.
type Entry struct {
	Path  string `json:"p"`
	Kind  Kind   `json:"t"`
	Size  int64  `json:"s,omitempty"`
	Mtime int64  `json:"m,omitempty"` // unix nanoseconds
	// Ino pairs moves only (same inode under a new path). Never part of Same:
	// exFAT and NFS invent inode numbers that change on remount.
	Ino uint64 `json:"i,omitempty"`
}

type Tree map[string]Entry

// Same reports whether a and b describe the same content for sync purposes.
// Mtimes compare at microsecond precision because filesystems and the wire
// disagree below that.
func Same(a, b Entry) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind == Dir {
		return true
	}
	return a.Size == b.Size && a.Mtime/1000 == b.Mtime/1000
}

// Cond is the precondition string the wire protocol uses for "what I believe is there".
func Cond(e *Entry) string {
	switch {
	case e == nil:
		return "absent"
	case e.Kind == Dir:
		return "dir"
	default:
		return "f:" + strconv.FormatInt(e.Size, 10) + ":" + strconv.FormatInt(e.Mtime, 10)
	}
}

// Matches reports whether the current entry (nil = absent) satisfies cond.
func Matches(cond string, cur *Entry) bool {
	if cond == "" {
		return true
	}
	if cond == "absent" || cond == "dir" {
		return Cond(cur) == cond
	}
	if cur == nil || cur.Kind != File {
		return false
	}
	var size, mtime int64
	if _, err := fmt.Sscanf(cond, "f:%d:%d", &size, &mtime); err != nil {
		return false
	}
	return Same(*cur, Entry{Kind: File, Size: size, Mtime: mtime})
}

var ignoredNames = map[string]bool{
	".DS_Store": true, "Icon\r": true, ".Trash": true, ".Trashes": true,
	".Spotlight-V100": true, ".fseventsd": true, ".TemporaryItems": true,
	".tailbox": true,
}

// Ignored reports whether a single path segment is never synced or listed.
func Ignored(name string) bool {
	if ignoredNames[name] {
		return true
	}
	return strings.HasPrefix(name, "._") ||
		strings.HasSuffix(name, ".tbpart") ||
		strings.HasPrefix(name, "~$") ||
		(strings.HasPrefix(name, ".~lock.") && strings.HasSuffix(name, "#"))
}

var ErrBadPath = errors.New("invalid path")

// Clean turns an untrusted relative path into canonical form (NFC, '/'-separated,
// no leading slash). "" and "/" mean the root and return "". Any '..' segment,
// NUL byte, or ignored segment is rejected.
func Clean(p string) (string, error) {
	p = norm.NFC.String(strings.ReplaceAll(p, "\\", "/"))
	if strings.ContainsRune(p, 0) {
		return "", ErrBadPath
	}
	p = strings.Trim(p, "/")
	if p == "" || p == "." {
		return "", nil
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || Ignored(seg) {
			return "", ErrBadPath
		}
	}
	return path.Clean(p), nil
}

// Snapshot is the result of scanning a folder.
type Snapshot struct {
	Entries Tree
	// Disk maps an NFC key to its on-disk relative path where the two differ
	// (macOS NFD names). Operate on Disk[key] when present, else key.
	Disk map[string]string
	// Opaque lists relative paths whose state is unknown or not syncable:
	// unreadable dirs, symlinks, special files, and names that collide after
	// NFC normalization. Sync emits no op at or under them and keeps their base.
	Opaque []string
	// RootIno identifies the root folder; a different inode means the folder was replaced.
	RootIno uint64
}

// OnDisk returns the real relative path for a key.
func (s *Snapshot) OnDisk(key string) string {
	if d, ok := s.Disk[key]; ok {
		return d
	}
	return key
}

// Known reports whether p is outside every opaque path.
func (s *Snapshot) Known(p string) bool {
	for _, u := range s.Opaque {
		if p == u || strings.HasPrefix(p, u+"/") {
			return false
		}
	}
	return true
}

func ino(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

// Scan walks root and returns every file and dir that sync cares about.
// A missing or non-directory root is an error, never an empty tree.
func Scan(root string) (*Snapshot, error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", root)
	}
	s := &Snapshot{Entries: Tree{}, Disk: map[string]string{}, RootIno: ino(st)}
	var walk func(rel, abs string)
	walk = func(rel, abs string) {
		des, err := os.ReadDir(abs)
		if err != nil {
			s.Opaque = append(s.Opaque, norm.NFC.String(rel))
			return
		}
		seen := map[string]string{}
		for _, de := range des {
			name := de.Name()
			if Ignored(name) {
				continue
			}
			diskRel := name
			if rel != "" {
				diskRel = rel + "/" + name
			}
			key := norm.NFC.String(diskRel)
			if _, dup := seen[key]; dup {
				s.dropSubtree(key)
				s.Opaque = append(s.Opaque, key)
				continue
			}
			seen[key] = diskRel
			t := de.Type()
			if t&fs.ModeSymlink != 0 || !(t.IsDir() || t.IsRegular()) {
				s.Opaque = append(s.Opaque, key)
				continue
			}
			info, err := de.Info()
			if err != nil {
				s.Opaque = append(s.Opaque, key)
				continue
			}
			if key != diskRel {
				s.Disk[key] = diskRel
			}
			if t.IsDir() {
				s.Entries[key] = Entry{Path: key, Kind: Dir, Ino: ino(info)}
				walk(diskRel, filepath.Join(abs, name))
				continue
			}
			s.Entries[key] = Entry{Path: key, Kind: File, Size: info.Size(), Mtime: info.ModTime().UnixNano(), Ino: ino(info)}
		}
	}
	walk("", root)
	return s, nil
}

func (s *Snapshot) dropSubtree(key string) {
	for p := range s.Entries {
		if p == key || strings.HasPrefix(p, key+"/") {
			delete(s.Entries, p)
			delete(s.Disk, p)
		}
	}
}

// FoldCollisions returns every path in t that collides with another path when
// compared case-insensitively (for a case-insensitive local volume).
func FoldCollisions(t Tree) []string {
	byFold := map[string][]string{}
	for p := range t {
		f := strings.ToLower(p)
		byFold[f] = append(byFold[f], p)
	}
	var out []string
	for _, ps := range byFold {
		if len(ps) > 1 {
			out = append(out, ps...)
		}
	}
	sort.Strings(out)
	return out
}

// Sorted returns entries ordered by path.
func (t Tree) Sorted() []Entry {
	out := make([]Entry, 0, len(t))
	for _, e := range t {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// ETag is a content hash of the listing, stable across scans of an unchanged tree.
func (t Tree) ETag() string {
	h := sha256.New()
	for _, e := range t.Sorted() {
		fmt.Fprintf(h, "%s\x00%c\x00%d\x00%d\n", e.Path, e.Kind, e.Size, e.Mtime/1000)
	}
	return hex.EncodeToString(h.Sum(nil))[:20]
}
