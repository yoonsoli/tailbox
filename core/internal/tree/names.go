package tree

import "strings"

var windowsDevices = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}

// windowsRefuses reports whether Windows cannot hold a file or folder under
// exactly this name: a reserved character (":" would name a data stream of
// another file), a control character, a trailing dot or space (Windows drops
// it, so "a." would land on "a"), or a device name such as CON or COM1, with
// or without an extension.
func windowsRefuses(name string) bool {
	if strings.ContainsAny(name, `<>:"/\|?*`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return true
	}
	for _, r := range name {
		if r < 0x20 {
			return true
		}
	}
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	if windowsDevices[base] {
		return true
	}
	if len(base) > 3 && (base[:3] == "COM" || base[:3] == "LPT") {
		n := base[3:]
		return len(n) == 1 && '0' <= n[0] && n[0] <= '9' || n == "¹" || n == "²" || n == "³"
	}
	return false
}
