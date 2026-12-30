//go:build !windows

package server

// signInToShare: here the system mounts a shared folder, with its own sign-in.
func signInToShare(*Config, string) (tried bool, err error) { return false, nil }
