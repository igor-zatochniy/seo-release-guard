//go:build !windows

package main

func desktopOpener() func(string) error { return nil }
