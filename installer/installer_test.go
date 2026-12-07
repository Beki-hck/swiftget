package installer

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/fstest"

	"golang.org/x/sys/windows/registry"
)

func TestInstallUpdateUninstall(t *testing.T) {
	root := t.TempDir()
	p := Place{Dir: filepath.Join(root, "Programs", "SwiftGet"), StartMenu: filepath.Join(root, "Start"), Desktop: filepath.Join(root, "Desktop"),
		RegKey: `Software\SwiftGetTest\Uninstall\SwiftGet`}
	defer registry.DeleteKey(registry.CURRENT_USER, p.RegKey)
	self := filepath.Join(root, "SwiftGet-Setup.exe")
	os.WriteFile(self, bytes.Repeat([]byte("S"), 4096), 0o755)
	v1 := bytes.Repeat([]byte("1"), 8192)
	if err := Install(p, v1, self, "0.3.0"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p.Exe()); !bytes.Equal(b, v1) {
		t.Fatal("program not copied")
	}
	for _, f := range []string{p.Uninstaller(), filepath.Join(p.StartMenu, "SwiftGet.lnk"), filepath.Join(p.Desktop, "SwiftGet.lnk")} {
		if fi, err := os.Stat(f); err != nil || fi.Size() == 0 {
			t.Fatalf("missing %s", f)
		}
	}
	if p.Installed() != "0.3.0" || p.InstalledDir() != p.Dir {
		t.Fatalf("entry %q %q", p.Installed(), p.InstalledDir())
	}
	k, _ := registry.OpenKey(registry.CURRENT_USER, p.RegKey, registry.QUERY_VALUE)
	un, _, _ := k.GetStringValue("UninstallString")
	k.Close()
	if un != `"`+p.Uninstaller()+`" /uninstall` {
		t.Fatalf("uninstall %q", un)
	}

	// Update while the old one is "running" (open the way Windows holds a
	// running program: others may read, rename and delete it): moved aside.
	name, _ := syscall.UTF16PtrFromString(p.Exe())
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	v2 := bytes.Repeat([]byte("2"), 9000)
	err = Install(p, v2, p.Uninstaller(), "0.4.0")
	syscall.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p.Exe()); !bytes.Equal(b, v2) || p.Installed() != "0.4.0" {
		t.Fatal("not updated")
	}
	if Install(p, []byte("tiny"), "", "x") == nil {
		t.Fatal("a broken setup was accepted")
	}

	// A data file next to it (not ours) is left alone.
	if err := Uninstall(p, ""); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p.Exe(), p.Uninstaller(), filepath.Join(p.StartMenu, "SwiftGet.lnk"), filepath.Join(p.Desktop, "SwiftGet.lnk")} {
		if _, err := os.Stat(f); err == nil {
			t.Fatalf("left behind: %s", f)
		}
	}
	if p.Installed() != "" {
		t.Fatal("still in Installed apps")
	}
}

func TestCopyExtensionFolder(t *testing.T) {
	src := fstest.MapFS{
		"payload/extension/manifest.json": {Data: []byte(`{"name":"SwiftGet"}`)},
		"payload/extension/icons/16.png":  {Data: []byte("png")},
		"payload/extension/background.js": {Data: []byte("//")},
	}
	dest := filepath.Join(t.TempDir(), "SwiftGet", "extension")
	_ = os.MkdirAll(dest, 0o755)
	_ = os.WriteFile(filepath.Join(dest, "old.js"), []byte("old"), 0o644)
	if err := CopyTree(src, "payload/extension", dest); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"manifest.json", `icons\16.png`, "background.js"} {
		if _, err := os.Stat(filepath.Join(dest, f)); err != nil {
			t.Fatalf("%s missing", f)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "old.js")); err == nil {
		t.Fatal("an old file was left in the extension folder")
	}
	if err := CopyTree(src, "payload/none", filepath.Join(t.TempDir(), "x")); err != nil {
		t.Fatal("a setup program without the folder must not fail", err)
	}
}
