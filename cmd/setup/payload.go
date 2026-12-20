//go:build !uninstaller

package main

import "embed"

// payload is what gets installed: SwiftGet.exe, uninstall.exe, the Chrome
// extension and the video tools (test.ps1 puts them there before building).
//
//go:embed payload
var payload embed.FS

const uninstaller = false
