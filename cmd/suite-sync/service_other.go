//go:build !windows

package main

func ranAsService() bool    { return false }
func ranAfterInstall() bool { return false }
