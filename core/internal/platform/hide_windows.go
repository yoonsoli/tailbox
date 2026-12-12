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
