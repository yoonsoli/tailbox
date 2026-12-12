package tree

import "strings"

// Storable reports whether this computer can hold every segment of the
// relative path p under exactly that name.
//
// ponytail: an 8.3 short name ("REPORT~1.PDF") passes. A server entry spelled
// exactly like the short name of a different local entry in the same folder
// reaches that entry: a file's no-replace commit fails and backs off, a folder
// merges. Refuse "~<digit>" stems of 8.3 shape if that ever happens.
func Storable(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if windowsRefuses(seg) {
			return false
		}
	}
	return true
}
