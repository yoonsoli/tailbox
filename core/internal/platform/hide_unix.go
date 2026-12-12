//go:build !windows

package platform

import "os/exec"

// Hide keeps a console program started from the windowless Windows app from
// flashing a console window. Elsewhere there is nothing to hide. It returns cmd.
func Hide(cmd *exec.Cmd) *exec.Cmd { return cmd }
