//go:build !windows

package tailscale

// installedCLI is the command inside the Mac app, which puts nothing on PATH.
func installedCLI() string { return "/Applications/Tailscale.app/Contents/MacOS/Tailscale" }
