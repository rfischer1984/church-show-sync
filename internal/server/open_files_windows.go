//go:build windows

package server

import "math"

// openFiles: Windows has no such limit worth counting.
func openFiles() uint64 { return math.MaxUint64 }
