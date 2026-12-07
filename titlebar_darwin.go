//go:build darwin

package main

import "github.com/egoist/mygo"

// mainTitleBar hides the main window's title bar on macOS, so the panes run
// to the top edge and the traffic lights sit in the row of the pane heads,
// centred on their 56 px (window.css keeps the source pane's language clear
// of them and lets the heads drag the window). With a title bar of its own
// the window kept a hairline under it in every theme.
func mainTitleBar(o *mygo.WindowOptions) {
	o.TitleBarStyle = mygo.TitleBarHidden
	o.TrafficLightPosition = &mygo.Point{X: 20, Y: 21}
}

// nativeTitleBar has nothing to colour: the page draws the title bar.
func nativeTitleBar(*mygo.Window, bool, uint32, uint32) {}
