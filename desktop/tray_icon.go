package main

import _ "embed"

// The tray icon ships inside the binary: the resources directory is not
// present when the app is built with plain go build, and a missing icon.png
// used to disable the tray without saying why.
//
//go:embed resources/icon.png
var trayIconPNG []byte
