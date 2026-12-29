//go:build !darwin && !linux && !windows

package server

import (
	"errors"
	"os"
)

// folderSpace isn't known here, so there's never a warning.
func folderSpace(*os.File) (free, total int64, err error) {
	return 0, 0, errors.ErrUnsupported
}
