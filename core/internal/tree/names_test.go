package tree

import "testing"

func TestWindowsRefuses(t *testing.T) {
	for name, refused := range map[string]bool{
		"12:30:00.log": true, "a<b": true, `quote"d`: true, "pipe|": true, "what?": true, "star*": true, `back\slash`: true,
		"tab\there": true, "ends.": true, "ends ": true, "CON": true, "con.txt": true, "Nul.tar.gz": true, "AUX .md": true,
		"COM1": true, "lpt9.log": true, "COM¹": true, "CONIN$": true,
		"report.pdf": false, "한글 문서.txt": false, ".hidden": false, "COM10": false, "LPT": false, "console.log": false,
		"CONFIG": false, "nul-ish": false, " leading space": false, "a.b.c": false, "COM1x": false,
	} {
		if got := windowsRefuses(name); got != refused {
			t.Errorf("windowsRefuses(%q) = %v, want %v", name, got, refused)
		}
	}
}
