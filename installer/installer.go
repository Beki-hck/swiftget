// Package installer puts SwiftGet on the computer like any Windows program:
// a folder (on D: when there is one), Start-menu and desktop icons, and an
// entry in Windows' "Installed apps" list with Uninstall. Updates use the
// same steps. App data (the list, settings) and downloads are never touched.
package installer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"swiftget/internal/drive"
	"swiftget/internal/proc"
)

// Place says where things go (the tests use a temp folder and another registry key).
type Place struct {
	Dir       string // the program folder
	StartMenu string // folder for the Start-menu icon ("" = none)
	Desktop   string // folder for the desktop icon ("" = none)
	RegKey    string // under HKEY_CURRENT_USER
}

// UninstallKey is where Windows looks for installed programs (for this user only: no admin needed).
const UninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\SwiftGet`

// Default is the usual place: D:\Programs\SwiftGet when D: is a disk with
// more room than C:, else the user's own programs folder on C:.
func Default() Place {
	dir := `D:\Programs\SwiftGet`
	if !drive.PreferD() {
		dir = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "SwiftGet")
	}
	if t := os.Getenv("SWIFTGET_SETUP_TEST"); t != "" { // the checks: everything inside one folder
		return Place{Dir: filepath.Join(t, "SwiftGet"), StartMenu: filepath.Join(t, "Start"), Desktop: filepath.Join(t, "Desktop"),
			RegKey: `Software\SwiftGetTest\Uninstall\SetupCheck`}
	}
	home, _ := os.UserHomeDir()
	return Place{
		Dir:       dir,
		StartMenu: filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`),
		Desktop:   filepath.Join(home, "Desktop"),
		RegKey:    UninstallKey,
	}
}

// Exe is the installed SwiftGet.exe.
func (p Place) Exe() string { return filepath.Join(p.Dir, "SwiftGet.exe") }

// Uninstaller is the small program kept for Uninstall.
func (p Place) Uninstaller() string { return filepath.Join(p.Dir, "Uninstall SwiftGet.exe") }

// Installed says which version is installed there ("" = none).
func (p Place) Installed() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, p.RegKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("DisplayVersion")
	return v
}

// InstalledDir is the folder a version was installed in before ("" = none).
func (p Place) InstalledDir() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, p.RegKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("InstallLocation")
	return v
}

// Install copies the program (exe = SwiftGet.exe's bytes) and the
// uninstaller (un = its bytes), makes the icons and
// the "Installed apps" entry. A running SwiftGet.exe is moved aside (Windows
// allows renaming a running program); it is removed next time.
func Install(p Place, exe, un []byte, version string) error {
	if len(exe) < 1024 || len(un) < 1024 {
		return errors.New("the setup program is broken (SwiftGet is missing inside it)")
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return fmt.Errorf("could not make the folder %s: %w", p.Dir, err)
	}
	// Old copies moved aside by an earlier update.
	olds, _ := filepath.Glob(filepath.Join(p.Dir, "*.old"))
	for _, o := range olds {
		_ = os.Remove(o)
	}
	target := p.Exe()
	if _, err := os.Stat(target); err == nil {
		aside := target + "." + fmt.Sprint(time.Now().UnixNano()) + ".old"
		if err := os.Rename(target, aside); err != nil {
			return fmt.Errorf("could not replace SwiftGet.exe (close SwiftGet and try again): %w", err)
		}
		_ = os.Remove(aside) // works when it was not running
	}
	if err := writeFile(target, exe); err != nil {
		return err
	}
	if err := writeFile(p.Uninstaller(), un); err != nil {
		return err
	}
	for _, dir := range []string{p.StartMenu, p.Desktop} {
		if dir != "" {
			if err := Shortcut(filepath.Join(dir, "SwiftGet.lnk"), target, p.Dir); err != nil {
				return err
			}
		}
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, p.RegKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("could not add SwiftGet to Installed apps: %w", err)
	}
	defer k.Close()
	for name, v := range map[string]string{
		"DisplayName":          "SwiftGet",
		"DisplayVersion":       version,
		"Publisher":            "SwiftGet",
		"DisplayIcon":          target + ",0",
		"InstallLocation":      p.Dir,
		"UninstallString":      `"` + p.Uninstaller() + `" /uninstall`,
		"QuietUninstallString": `"` + p.Uninstaller() + `" /uninstall /quiet`,
	} {
		if err := k.SetStringValue(name, v); err != nil {
			return err
		}
	}
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	return nil
}

// Uninstall removes the program, its icons and its entry. The list,
// settings and downloads stay. The uninstaller cannot delete itself while it
// runs, so a short hidden command removes it (and the folder) a moment later.
func Uninstall(p Place, running string) error {
	if err := CloseRunning(p); err != nil {
		return err
	}
	for _, dir := range []string{p.StartMenu, p.Desktop} {
		if dir != "" {
			_ = os.Remove(filepath.Join(dir, "SwiftGet.lnk"))
		}
	}
	if err := os.Remove(p.Exe()); err != nil && !os.IsNotExist(err) {
		return errStillOpen
	}
	olds, _ := filepath.Glob(filepath.Join(p.Dir, "*.old"))
	for _, o := range olds {
		_ = os.Remove(o)
	}
	for _, f := range []string{"extension", "tools", "LICENSE", "THIRD_PARTY_NOTICES.txt"} {
		_ = os.RemoveAll(filepath.Join(p.Dir, f))
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, p.RegKey)
	un := p.Uninstaller()
	if running != "" && strings.EqualFold(filepath.Clean(running), filepath.Clean(un)) {
		// Deleted after this program ends: tried every second for 10 minutes, as
		// its last box ("SwiftGet was removed") may stay open for a while.
		// The whole line is given as it is: Go would put \ before the quotes,
		// which cmd.exe does not understand (the uninstaller used to stay behind).
		cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"))
		cmd.Dir = os.TempDir() // a folder in use cannot be removed
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000,
			CmdLine: fmt.Sprintf(`cmd.exe /d /s /c "for /l %%i in (1,1,600) do @(ping 127.0.0.1 -n 2 >nul & del /f /q "%s" & if not exist "%s" (rmdir "%s" & exit))"`, un, un, p.Dir)}
		return cmd.Start()
	}
	_ = os.Remove(un)
	_ = os.Remove(p.Dir) // only if empty
	return nil
}

// Shortcut makes a .lnk file (with Windows' own shortcut maker, through PowerShell).
func Shortcut(lnk, target, workDir string) error {
	if err := os.MkdirAll(filepath.Dir(lnk), 0o755); err != nil {
		return err
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	script := "$s=(New-Object -ComObject WScript.Shell).CreateShortcut(" + q(lnk) + ");$s.TargetPath=" + q(target) +
		";$s.WorkingDirectory=" + q(workDir) + ";$s.IconLocation=" + q(target+",0") + ";$s.Description='SwiftGet download manager';$s.Save()"
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("could not make the icon %s: %v %s", filepath.Base(lnk), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeFile(path string, b []byte) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return fmt.Errorf("could not write %s: %w", filepath.Base(path), err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("could not write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// CopyTree writes the files under root of fsys into dest (the Chrome
// extension folder). Old files there are replaced; the folder is made fresh.
func CopyTree(fsys fs.FS, root, dest string) error {
	if _, err := fs.Stat(fsys, root); err != nil {
		return nil // not in this setup program
	}
	_ = os.RemoveAll(dest)
	return fs.WalkDir(fsys, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(path, root), "/")
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := fs.ReadFile(fsys, path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

// CloseRunning closes the SwiftGet that runs from p's folder, the safe way (it
// saves its list first), so the old one does not go on running after an
// update. Downloads carry on when SwiftGet starts again.
func CloseRunning(p Place) error {
	pids := runningFrom(p.Exe())
	if len(pids) == 0 {
		return nil
	}
	if err := exec.Command(p.Exe(), "/quit").Start(); err != nil {
		return errStillOpen
	}
	for end := time.Now().Add(CloseWait); ; time.Sleep(200 * time.Millisecond) {
		left := 0
		for _, pid := range runningFrom(p.Exe()) {
			for _, old := range pids {
				if pid == old {
					left++
				}
			}
		}
		if left == 0 {
			return nil
		}
		if time.Now().After(end) {
			return errStillOpen
		}
	}
}

// CloseWait is how long a closing SwiftGet gets (it ends by itself within 20 s).
var CloseWait = 40 * time.Second

var errStillOpen = errors.New("SwiftGet is still open. Close it (right-click its icon by the clock > Quit) and try again.")

// runningFrom lists the programs running from exactly this file.
func runningFrom(exe string) []uint32 {
	var out []uint32
	for _, e := range proc.List() {
		if !strings.EqualFold(e.Name, filepath.Base(exe)) {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.PID)
		if err != nil {
			continue
		}
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		err = windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
		_ = windows.CloseHandle(h)
		if err == nil && strings.EqualFold(filepath.Clean(windows.UTF16ToString(buf[:n])), filepath.Clean(exe)) {
			out = append(out, e.PID)
		}
	}
	return out
}

// WaitExit waits (up to a minute) for the program with this process id to end.
func WaitExit(pid int) {
	h, err := syscall.OpenProcess(0x00100000 /* SYNCHRONIZE */, false, uint32(pid))
	if err != nil {
		return // already gone
	}
	defer syscall.CloseHandle(h)
	_, _ = syscall.WaitForSingleObject(h, 60_000)
}
