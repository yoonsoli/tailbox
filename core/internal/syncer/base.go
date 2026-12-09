package syncer

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"tailbox/internal/tree"
)

// BaseEntry is one path as each side reported it after the last successful op.
// Local changes are judged against L and remote changes against R, so a side
// with coarser mtimes never looks changed by its own upload.
type BaseEntry struct {
	L tree.Entry `json:"l"`
	R tree.Entry `json:"r"`
}

type Base struct {
	RemoteID string               `json:"remoteId"` // server /ping rootId
	LocalID  string               `json:"localId"`  // <local>/.tailbox/id content + ":" + root inode
	Entries  map[string]BaseEntry `json:"entries"`
}

// Hold is a set of deletes the mass-delete guard is waiting on the user for.
type Hold struct {
	Side  string   `json:"side"` // "local" | "remote": where the files would be deleted
	Paths []string `json:"paths"`
	Files int      `json:"files"`
}

type state struct {
	Base
	Held *Hold `json:"held,omitempty"`
}

func loadState(p string) (st state, found bool, err error) {
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return state{Base: Base{Entries: map[string]BaseEntry{}}}, false, nil
	}
	if err != nil {
		return st, false, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, true, fmt.Errorf("state file %s is damaged: %w", p, err)
	}
	if st.Entries == nil {
		st.Entries = map[string]BaseEntry{}
	}
	return st, true, nil
}

func writeAtomic(p string, data []byte) error {
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(p)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync() // F_FULLFSYNC on darwin
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		os.Remove(f.Name())
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

func (b Base) files() (n int, bytes int64) {
	for _, e := range b.Entries {
		if e.L.Kind == tree.File {
			n++
			bytes += e.L.Size
		}
	}
	return n, bytes
}

func moveKeys[V any](m map[string]V, from, to string, dir bool, rename func(V, string) V) {
	if !dir {
		if v, ok := m[from]; ok {
			delete(m, from)
			m[to] = rename(v, to)
		}
		return
	}
	moved := map[string]V{}
	for k, v := range m {
		if k == from || strings.HasPrefix(k, from+"/") {
			delete(m, k)
			moved[to+k[len(from):]] = v
		}
	}
	for k, v := range moved {
		m[k] = rename(v, k)
	}
}

func entryAt(e tree.Entry, p string) tree.Entry { e.Path = p; return e }

func baseAt(e BaseEntry, p string) BaseEntry {
	e.L.Path, e.R.Path = p, p
	return e
}
