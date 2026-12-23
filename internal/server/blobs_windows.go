//go:build windows

package server

// Windows can't fsync a folder; Rust skips it there too.
func isUnsupportedSync(err error) bool { return true }
