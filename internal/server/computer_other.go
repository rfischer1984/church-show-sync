//go:build !windows

package server

// There are no installers for other systems yet.

func computerSleeps() (bool, error) { return false, nil }

func onlyPublicNetworks() (bool, error) { return false, nil }

// aboutFolder is more to say about a folder that can't be opened.
func aboutFolder(string) string { return "" }
