package tray

import _ "embed"

//go:embed swiftget.ico
var icon []byte

// Icon is SwiftGet's icon as an .ico file (made by cmd/mkappicon).
func Icon() []byte { return icon }
