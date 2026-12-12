//go:build unix

package server

import (
	"os"
	"syscall"
)

func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }

func unlockFile(f *os.File) { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

var osErrRows = []errRow{
	{syscall.ENOTDIR, 409, "exists"},
	{syscall.ENOTEMPTY, 409, "not_empty"},
	{syscall.EINVAL, 400, "bad_path"},
	{syscall.ENAMETOOLONG, 400, "bad_path"},
}
