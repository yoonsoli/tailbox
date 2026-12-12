package tailscale

import (
	"os"
	"path/filepath"
)

// installedCLI is where the Windows installer puts tailscale.exe, for an app
// started before PATH picked it up.
func installedCLI() string {
	return filepath.Join(os.Getenv("ProgramFiles"), "Tailscale", "tailscale.exe")
}
