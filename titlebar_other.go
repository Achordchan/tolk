//go:build !darwin && !windows

package main

import "github.com/egoist/mygo"

func mainTitleBar(*mygo.WindowOptions) {}

func nativeTitleBar(*mygo.Window, bool, uint32, uint32) {}
