//go:build !windows

package server

// installedDefaults: there are no installers for other systems yet.
func installedDefaults() *installed { return nil }
