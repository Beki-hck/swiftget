package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"swiftget/internal/proc"
	"syscall"
	"time"
)

// Scanner checks a finished file. It returns one of ScanSafe, ScanThreat or
// ScanNotScanned, plus a short sentence for the window.
type Scanner func(ctx context.Context, path string) (result, detail string)

// findDefender finds Windows Defender's command-line scanner, MpCmdRun.exe.
// The newest copy lives in ProgramData\...\Platform\<version>\.
func findDefender() string {
	if pd := os.Getenv("ProgramData"); pd != "" {
		m, _ := filepath.Glob(filepath.Join(pd, `Microsoft\Windows Defender\Platform\*\MpCmdRun.exe`))
		if len(m) > 0 {
			sort.Strings(m)
			return m[len(m)-1]
		}
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		p := filepath.Join(pf, `Windows Defender\MpCmdRun.exe`)
		if exists(p) {
			return p
		}
	}
	return ""
}

// DefenderScan scans one file with Windows Defender. If Defender finds a
// threat it also locks the file away (quarantine), as it normally does.
func DefenderScan(ctx context.Context, path string) (string, string) {
	exe := findDefender()
	if exe == "" {
		return ScanNotScanned, "Windows Defender was not found, so this file was not scanned."
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-Scan", "-ScanType", "3", "-File", path)
	proc.Guard(cmd) // stopping ends every copy it started
	// Run without flashing a black console window.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	err := cmd.Run()
	if err == nil {
		return ScanSafe, "Checked by Windows Defender: no threats found."
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 2 {
		return ScanThreat, "Windows Defender found a threat in this file and locked it away. Do not open it."
	}
	if ctx.Err() != nil {
		return ScanNotScanned, "The virus scan took too long and was stopped."
	}
	return ScanNotScanned, "Windows Defender could not scan this file (it may be switched off, or another antivirus is in charge)."
}
