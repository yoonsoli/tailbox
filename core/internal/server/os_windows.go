package server

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}

func unlockFile(f *os.File) {
	windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
}

// errors.Is already maps ERROR_DIR_NOT_EMPTY to fs.ErrExist, like ENOTEMPTY.
var osErrRows = []errRow{
	{windows.ERROR_DIRECTORY, 409, "exists"}, // a path component is a file
	{windows.ERROR_INVALID_NAME, 400, "bad_path"},
	{windows.ERROR_BAD_PATHNAME, 400, "bad_path"},
	{windows.ERROR_FILENAME_EXCED_RANGE, 400, "bad_path"},
}
