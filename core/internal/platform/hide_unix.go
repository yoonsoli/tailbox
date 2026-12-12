//go:build !windows

// Package platform holds what differs between the operating systems TailBox
// runs on and is used by more than one package.
package platform

import "os/exec"

// Hide keeps a console program started from the windowless Windows app from
// flashing a console window. Elsewhere there is nothing to hide. It returns cmd.
func Hide(cmd *exec.Cmd) *exec.Cmd { return cmd }
