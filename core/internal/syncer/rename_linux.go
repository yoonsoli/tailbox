package syncer

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameAt renames within already-opened dirs, so no path component is resolved
// twice. swap exchanges the two names; otherwise an existing target is EEXIST.
func renameAt(fromDir *os.File, from string, toDir *os.File, to string, swap bool) error {
	flag := uint(unix.RENAME_NOREPLACE)
	if swap {
		flag = unix.RENAME_EXCHANGE
	}
	return unix.Renameat2(int(fromDir.Fd()), from, int(toDir.Fd()), to, flag)
}
