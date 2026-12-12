package platform

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Hide keeps a console program (ssh, tailscale, powershell) started from the
// windowless app from flashing a console window. It returns cmd.
func Hide(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

// HideFolder marks a folder hidden, which a leading dot does elsewhere, so
// File Explorer does not show .tailbox in every drive.
func HideFolder(p string) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return
	}
	if a, err := windows.GetFileAttributes(u); err == nil {
		windows.SetFileAttributes(u, a|windows.FILE_ATTRIBUTE_HIDDEN)
	}
}
