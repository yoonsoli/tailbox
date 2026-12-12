package tree

import (
	"io/fs"
	"strings"

	"golang.org/x/sys/windows"
)

// FileID identifies the file or folder at abs by its NTFS file index, which a
// rename keeps, so a rename can be told from a delete plus a create. Windows
// FileInfo carries no ID, so this opens abs for attributes only (no sharing
// conflict with other programs, no cloud-file download). 0 means unknown.
//
// ponytail: one open per entry makes a scan of 100,000 files cost about a
// second more than on macOS; read the IDs while listing each folder
// (GetFileInformationByHandleEx with FileIdBothDirectoryInfo) if that shows up.
func FileID(_ fs.FileInfo, abs string) uint64 {
	p, err := windows.UTF16PtrFromString(longPath(abs))
	if err != nil {
		return 0
	}
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var d windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &d) != nil {
		return 0
	}
	return uint64(d.FileIndexHigh)<<32 | uint64(d.FileIndexLow)
}

// longPath lets CreateFile reach paths past 260 characters, as package os does.
func longPath(p string) string {
	switch {
	case strings.HasPrefix(p, `\\?\`):
		return p
	case strings.HasPrefix(p, `\\`):
		return `\\?\UNC\` + p[2:]
	case len(p) >= 3 && p[1] == ':' && p[2] == '\\':
		return `\\?\` + p
	}
	return p
}
