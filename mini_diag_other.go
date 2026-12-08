//go:build !windows

package main

func collectMiniDiag(uintptr) (miniDiag, bool) { return miniDiag{}, false }
