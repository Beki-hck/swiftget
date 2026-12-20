// Command setup is SwiftGet-Setup.exe: it installs SwiftGet (with SwiftGet.exe
// and the video tools inside it) and updates it. Built with -tags uninstaller
// it is the small "Uninstall SwiftGet.exe".
//
//	SwiftGet-Setup.exe               asks, installs, offers to start SwiftGet
//	SwiftGet-Setup.exe /quiet        installs without asking
//	SwiftGet-Setup.exe /update /wait=<pid>   waits for SwiftGet to close, updates, starts it
//	"Uninstall SwiftGet.exe" /uninstall [/quiet]
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"swiftget/installer"
)

func main() {
	quiet, update, uninstall, wait := false, false, uninstaller, 0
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
	fail := func(title, msg string) {
		if !quiet {
			dialog{title: title, text: msg, otherBtn: "Close"}.show()
		}
		os.Exit(1)
	}

	if uninstall {
		if !quiet && !(dialog{title: "Remove SwiftGet from this computer?", text: "Your downloaded files, your list and your settings stay.",
			goBtn: "Remove", otherBtn: "Cancel"}).show() {
			return
		}
		if err := installer.Uninstall(p, self); err != nil {
			fail("SwiftGet was not removed", err.Error())
		}
		if !quiet {
			dialog{title: "SwiftGet was removed", text: "If you added SwiftGet to Chrome, remove it there too: type chrome://extensions in Chrome's address bar and press Remove on SwiftGet.",
				otherBtn: "Close"}.show()
		}
		return
	}

	ver := "?"
	if b, err := payload.ReadFile("payload/version.txt"); err == nil {
		ver = strings.TrimSpace(string(b))
	}
	old := p.Installed()
	if !quiet {
		q := dialog{title: "Install SwiftGet " + ver, goBtn: "Install", otherBtn: "Cancel",
			text: "A fast, free download manager. Everything it needs is included.\n\nIt goes in " + p.Dir + ", with icons in the Start menu and on the desktop."}
		if old != "" {
			q.title, q.goBtn = "Update SwiftGet "+old+" to "+ver, "Update"
			q.text = "Your list, settings and downloads stay as they are. If SwiftGet is open, it is closed first; downloads carry on when it starts again."
			if old == ver {
				q.title, q.goBtn = "Install SwiftGet "+ver+" again", "Install"
			}
		}
		if !q.show() {
			return
		}
	}
	if wait > 0 {
		installer.WaitExit(wait)
	}
	var err error
	if quiet {
		err = install(p, ver)
	} else {
		dialog{title: "Installing SwiftGet…", text: "This takes a few seconds.", otherBtn: "Close", work: func() { err = install(p, ver) }}.show()
	}
	if err != nil {
		fail("SwiftGet could not be installed", err.Error())
	}
	start := update
	if !quiet {
		d := dialog{title: "SwiftGet " + ver + " is installed", goBtn: "Start SwiftGet", otherBtn: "Close",
			text: "When it starts, a short guide shows how to add SwiftGet to Chrome."}
		if old != "" {
			d.text = "SwiftGet's Chrome extension was updated too. Chrome picks it up by itself when SwiftGet runs."
		}
		start = d.show()
	}
	if start {
		cmd := exec.Command(p.Exe())
		cmd.Dir = p.Dir
		_ = cmd.Start()
	}
}

// install puts everything in its place.
func install(p installer.Place, ver string) error {
	exe, err := payload.ReadFile("payload/SwiftGet.exe")
	if err != nil {
		return errors.New("This setup program is broken: SwiftGet is missing inside it. Download it again.")
	}
	un, err := payload.ReadFile("payload/uninstall.exe")
	if err != nil {
		return errors.New("This setup program is broken: the uninstaller is missing inside it. Download it again.")
	}
	if err := installer.CloseRunning(p); err != nil {
		return err
	}
	if err := installer.Install(p, exe, un, ver); err != nil {
		return err
	}
	// The Chrome extension goes next to SwiftGet (Chrome's "Load unpacked" picks this folder).
	if err := installer.CopyTree(payload, "payload/extension", filepath.Join(p.Dir, "extension")); err != nil {
		return errors.New("SwiftGet is there, but its Chrome extension folder could not be written: " + err.Error())
	}
	// yt-dlp and FFmpeg go in the tools folder next to SwiftGet, so videos work at once.
	if err := installer.InstallTools(payload, "payload/tools", filepath.Join(p.Dir, "tools")); err != nil {
		return errors.New("SwiftGet is there, but its video tools could not be written, so videos will not download: " + err.Error())
	}
	for _, f := range []string{"LICENSE", "THIRD_PARTY_NOTICES.txt"} {
		if b, err := payload.ReadFile("payload/" + f); err == nil {
			_ = os.WriteFile(filepath.Join(p.Dir, f), b, 0o644)
		}
	}
	p.SetSize()
	return nil
}
