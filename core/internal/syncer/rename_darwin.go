package syncer

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameAt renames within already-opened dirs, so no path component is resolved
// twice. swap exchanges the two names; otherwise an existing target is EEXIST.
func renameAt(fromDir *os.File, from string, toDir *os.File, to string, swap bool) error {
	flag := uint32(unix.RENAME_EXCL)
	if swap {
		flag = unix.RENAME_SWAP
	}
	return unix.RenameatxNp(int(fromDir.Fd()), from, int(toDir.Fd()), to, flag)
}
