//go:build !windows

package server

func isUnsupportedSync(err error) bool { return false }
