//go:build unix

package tree

// Storable reports whether this computer can hold every segment of the
// relative path p under exactly that name. Any name Clean accepts fits here.
func Storable(string) bool { return true }
