// Command setup is SwiftGet-Setup.exe: it installs SwiftGet (with SwiftGet.exe
// inside it), updates it, and is kept as "Uninstall SwiftGet.exe".
//
//	SwiftGet-Setup.exe               asks, installs, offers to start SwiftGet
//	SwiftGet-Setup.exe /quiet        installs without asking
//	SwiftGet-Setup.exe /update /wait=<pid>   waits for SwiftGet to close, updates, starts it
//	"Uninstall SwiftGet.exe" /uninstall [/quiet]
package main

import (
	"embed"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"swiftget/installer"
)

//go:embed payload
var payload embed.FS

var pMessageBoxW = syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW")

const (
	mbOK        = 0x0
	mbYesNo     = 0x4
	mbIconInfo  = 0x40
	mbIconWarn  = 0x30
	mbIconQuest = 0x20
	idYes       = 6
)

func box(text string, flags uintptr) int {
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString("SwiftGet setup")
	r, _, _ := pMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return int(r)
}

func main() {
	quiet, update, uninstall, wait := false, false, false, 0
	for _, a := range os.Args[1:] {
		switch a = strings.ToLower(a); {
		case a == "/quiet":
			quiet = true
		case a == "/update":
			update, quiet = true, true
		case a == "/uninstall":
			uninstall = true
		case strings.HasPrefix(a, "/wait="):
			wait, _ = strconv.Atoi(strings.TrimPrefix(a, "/wait="))
		}
	}
	p := installer.Default()
	if d := p.InstalledDir(); d != "" {
		p.Dir = d // keep it where it was
	}
	self, _ := os.Executable()
	fail := func(msg string) {
		if !quiet {
			box(msg, mbOK|mbIconWarn)
		}
		os.Exit(1)
	}

	if uninstall {
		if !quiet && box("Remove SwiftGet from this computer?\n\nYour downloaded files, your list and your settings stay.", mbYesNo|mbIconQuest) != idYes {
			return
		}
		if err := installer.Uninstall(p, self); err != nil {
			fail(err.Error())
		}
		if !quiet {
			box("SwiftGet was removed.", mbOK|mbIconInfo)
		}
		return
	}

	exe, err := payload.ReadFile("payload/SwiftGet.exe")
	if err != nil {
		fail("This setup program is broken: SwiftGet is missing inside it.")
	}
	ver := "?"
	if b, err := payload.ReadFile("payload/version.txt"); err == nil {
		ver = strings.TrimSpace(string(b))
	}
	if !quiet {
		q := "Install SwiftGet " + ver + "?\n\nIt goes in " + p.Dir + ", with icons in the Start menu and on the desktop."
		if old := p.Installed(); old != "" {
			q = "Update SwiftGet " + old + " to " + ver + "?\n\nYour list, settings and downloads stay as they are."
		}
		if box(q, mbYesNo|mbIconQuest) != idYes {
			return
		}
	}
	if wait > 0 {
		installer.WaitExit(wait)
	}
	if err := installer.Install(p, exe, self, ver); err != nil {
		fail("SwiftGet could not be installed: " + err.Error())
	}
	// The Chrome extension goes next to SwiftGet (Chrome's "Load unpacked" picks this folder).
	if err := installer.CopyTree(payload, "payload/extension", filepath.Join(p.Dir, "extension")); err != nil {
		fail("SwiftGet is installed, but its Chrome extension folder could not be written: " + err.Error())
	}
	start := update
	if !quiet {
		start = box("SwiftGet "+ver+" is installed. Start it now?", mbYesNo|mbIconInfo) == idYes
	}
	if start {
		cmd := exec.Command(p.Exe())
		cmd.Dir = p.Dir
		_ = cmd.Start()
	}
}
