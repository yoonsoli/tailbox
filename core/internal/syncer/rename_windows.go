package syncer

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// renameAt renames within already-opened dirs: the source is opened relative
// to fromDir and given its new name relative to toDir, so no path component is
// resolved twice. swap exchanges the two names; otherwise an existing target
// is ERROR_ALREADY_EXISTS, which errors.Is reports as fs.ErrExist.
func renameAt(fromDir *os.File, from string, toDir *os.File, to string, swap bool) error {
	fd, td := windows.Handle(fromDir.Fd()), windows.Handle(toDir.Fd())
	var err error
	if swap {
		err = swapAt(fd, from, td, to)
	} else {
		err = renameIn(fd, from, td, to)
	}
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}

// swapAt exchanges two names.
//
// ponytail: Windows has no atomic exchange, so this is three no-replace
// renames: the target aside, the new file in, the old file to the new file's
// name. A crash between the first two leaves the target missing; the next
// cycle sees a remote edit against a local delete and downloads again, and
// sweepParts trashes the set-aside .tbpart after a day. An editor saving in
// that gap keeps its file: the second rename refuses to replace it.
func swapAt(fromDir windows.Handle, from string, toDir windows.Handle, to string) error {
	aside := "." + to + "." + randHex(6) + ".tbpart"
	if err := renameIn(toDir, to, toDir, aside); err != nil {
		return err
	}
	if err := renameIn(fromDir, from, toDir, to); err != nil {
		renameIn(toDir, aside, toDir, to)
		return err
	}
	return renameIn(toDir, aside, fromDir, from)
}

type fileRenameInformation struct {
	ReplaceIfExists uint32
	RootDirectory   windows.Handle
	FileNameLength  uint32
	FileName        [1]uint16
}

func renameIn(fromDir windows.Handle, from string, toDir windows.Handle, to string) error {
	name, err := windows.NewNTUnicodeString(from)
	if err != nil {
		return err
	}
	oa := &windows.OBJECT_ATTRIBUTES{RootDirectory: fromDir, ObjectName: name}
	oa.Length = uint32(unsafe.Sizeof(*oa))
	var h windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&h, windows.DELETE|windows.SYNCHRONIZE, oa, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	if err != nil {
		return dosErr(err)
	}
	defer windows.CloseHandle(h)
	to16, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	to16 = to16[:len(to16)-1]
	var info *fileRenameInformation
	buf := make([]byte, unsafe.Offsetof(info.FileName)+uintptr(len(to16))*2)
	info = (*fileRenameInformation)(unsafe.Pointer(&buf[0]))
	info.RootDirectory = toDir
	info.FileNameLength = uint32(len(to16) * 2)
	copy(unsafe.Slice(&info.FileName[0], len(to16)), to16)
	return dosErr(windows.NtSetInformationFile(h, &iosb, &buf[0], uint32(len(buf)), windows.FileRenameInformation))
}

// dosErr turns an NTSTATUS into the Win32 error package os and errors.Is know.
func dosErr(err error) error {
	if st, ok := err.(windows.NTStatus); ok {
		return st.Errno()
	}
	return err
}
