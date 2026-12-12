package main

import (
	"os"

	"tailbox/internal/winshell"
)

// startShell runs the tray app when TailBox.exe, the GUI build of this
// program, starts with no arguments. The console build prints usage instead.
func startShell() bool {
	if !winshell.IsGUI() {
		return false
	}
	if winshell.Run(version) != nil {
		os.Exit(1)
	}
	return true
}
