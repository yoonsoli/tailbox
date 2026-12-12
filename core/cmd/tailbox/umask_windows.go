package main

// Windows has no umask; a Unix socket there takes its folder's permissions.
func umask(int) int { return 0 }
