package installer

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"os/exec"

	"golang.org/x/sys/windows/registry"
)

// InstallTools unpacks the programs under root of fsys (<name>.gz, named in
// list.txt with version and fingerprint) into dest. The yt-dlp that is already
// there stays when it is as new or newer: it keeps itself up to date.
func InstallTools(fsys fs.FS, root, dest string) error {
	list, err := fs.ReadFile(fsys, root+"/list.txt")
	if err != nil {
		return nil // not in this setup program
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	olds, _ := filepath.Glob(filepath.Join(dest, "*.old"))
	for _, o := range olds {
		_ = os.Remove(o)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(list)), "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != filepath.Base(f[0]) {
			return fmt.Errorf("the list of tools is broken: %q", line)
		}
		name, version, sha := f[0], f[1], f[2]
		target := filepath.Join(dest, name)
		if b, err := os.ReadFile(target); err == nil {
			if fingerprint(b) == sha {
				continue
			}
			// Versions are dates like 2026.12.12, so they compare as text.
			if name == "yt-dlp.exe" && toolVersion(target) >= version {
				continue
			}
		}
		b, err := ungzip(fsys, root+"/"+name+".gz")
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if fingerprint(b) != sha {
			return fmt.Errorf("%s is damaged in this setup program (download it again)", name)
		}
		if _, err := os.Stat(target); err == nil { // may be running: moved aside, gone next time
			aside := fmt.Sprintf("%s.%d.old", target, time.Now().UnixNano())
			if err := os.Rename(target, aside); err != nil {
				return fmt.Errorf("could not replace %s: %w", name, err)
			}
			_ = os.Remove(aside)
		}
		if err := writeFile(target, b); err != nil {
			return err
		}
	}
	if b, err := fs.ReadFile(fsys, root+"/README.txt"); err == nil {
		return os.WriteFile(filepath.Join(dest, "README.txt"), b, 0o644)
	}
	return nil
}

func fingerprint(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func ungzip(fsys fs.FS, path string) ([]byte, error) {
	z, err := fs.ReadFile(fsys, path)
	if err != nil {
		return nil, err
	}
	r, err := gzip.NewReader(bytes.NewReader(z))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// toolVersion asks a program for its version ("" when it does not run: then it is replaced).
var toolVersion = func(exe string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.WaitDelay = 3 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// SetSize tells Windows' "Installed apps" list how big the program folder is.
func (p Place) SetSize() {
	var n int64
	_ = filepath.WalkDir(p.Dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	k, err := registry.OpenKey(registry.CURRENT_USER, p.RegKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	_ = k.SetDWordValue("EstimatedSize", uint32(n/1024))
}
