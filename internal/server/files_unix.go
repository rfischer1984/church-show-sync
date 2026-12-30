//go:build !windows

package server

import "os"

func mayBeBusy(error) bool { return false }

func moveFile(from, to string) error { return os.Rename(from, to) }
