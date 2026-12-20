//go:build uninstaller

package main

import "embed"

// Built with -tags uninstaller this is "Uninstall SwiftGet.exe": small, with
// nothing inside, and all it does is uninstall.
var payload embed.FS

const uninstaller = true
