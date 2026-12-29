//go:build !darwin && !linux && !windows

package server

import "errors"

const exampleFolder = "/mnt/backup"

// folderDisk isn't known here, so a folder from the setup file waits for an admin.
func folderDisk(string) (string, error) { return "", errors.New("not known on this system") }
