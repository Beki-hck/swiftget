// Package installer puts SwiftGet on the computer like any Windows program:
// a folder (on D: when there is one), Start-menu and desktop icons, and an
// entry in Windows' "Installed apps" list with Uninstall. Updates use the
// same steps. App data (the list, settings) and downloads are never touched.
package installer

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows/registry"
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

// Default is the usual place: D:\Programs\SwiftGet when D: exists, else
// the user's own programs folder on C:.
func Default() Place {
	dir := `D:\Programs\SwiftGet`
	if _, err := os.Stat(`D:\`); err != nil {
		dir = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "SwiftGet")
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

// Uninstaller is the copy of the setup program kept for Uninstall.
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

// Install copies the program (exe = SwiftGet.exe's bytes) and the setup
// program itself (self = its path, kept for Uninstall), makes the icons and
// the "Installed apps" entry. A running SwiftGet.exe is moved aside (Windows
// allows renaming a running program); it is removed next time.
func Install(p Place, exe []byte, self, version string) error {
	if len(exe) < 1024 {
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
	if self != "" && !strings.EqualFold(filepath.Clean(self), filepath.Clean(p.Uninstaller())) {
		if err := copyFile(self, p.Uninstaller()); err != nil {
			return err
		}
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
	size := uint32(len(exe) / 1024)
	if fi, err := os.Stat(p.Uninstaller()); err == nil {
		size += uint32(fi.Size() / 1024)
	}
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
	_ = k.SetDWordValue("EstimatedSize", size)
	_ = k.SetDWordValue("NoModify", 1)
	_ = k.SetDWordValue("NoRepair", 1)
	return nil
}

// Uninstall removes the program, its icons and its entry. The list,
// settings and downloads stay. The uninstaller cannot delete itself while it
// runs, so a short hidden command removes it (and the folder) a moment later.
func Uninstall(p Place, running string) error {
	for _, dir := range []string{p.StartMenu, p.Desktop} {
		if dir != "" {
			_ = os.Remove(filepath.Join(dir, "SwiftGet.lnk"))
		}
	}
	if err := os.Remove(p.Exe()); err != nil && !os.IsNotExist(err) {
		return errors.New("SwiftGet is still open. Close it (right-click its icon by the clock > Quit) and try again.")
	}
	olds, _ := filepath.Glob(filepath.Join(p.Dir, "*.old"))
	for _, o := range olds {
		_ = os.Remove(o)
	}
	_ = os.RemoveAll(filepath.Join(p.Dir, "extension"))
	_ = registry.DeleteKey(registry.CURRENT_USER, p.RegKey)
	un := p.Uninstaller()
	if running != "" && strings.EqualFold(filepath.Clean(running), filepath.Clean(un)) {
		// Deleted after this program ends (ping = a 2-second wait).
		cmd := exec.Command("cmd.exe", "/c", fmt.Sprintf(`ping 127.0.0.1 -n 3 >nul & del /f /q "%s" & rmdir "%s"`, un, p.Dir))
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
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

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	b, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	return writeFile(to, b)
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

// WaitExit waits (up to a minute) for the program with this process id to end.
func WaitExit(pid int) {
	h, err := syscall.OpenProcess(0x00100000 /* SYNCHRONIZE */, false, uint32(pid))
	if err != nil {
		return // already gone
	}
	defer syscall.CloseHandle(h)
	_, _ = syscall.WaitForSingleObject(h, 60_000)
}
