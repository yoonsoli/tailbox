//go:build unix

package tree

import (
	"io/fs"
	"syscall"
)

// FileID identifies the file or folder fi describes (its inode), so a rename
// can be told from a delete plus a create. abs is fi's absolute path; platforms
// whose FileInfo lacks an ID read it from there. 0 means unknown.
func FileID(fi fs.FileInfo, abs string) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}
