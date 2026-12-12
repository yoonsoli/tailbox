//go:build !windows

package main

// startShell runs the Windows tray app; elsewhere the app is a separate shell.
func startShell() bool { return false }
