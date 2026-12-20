package installer

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func packed(s string) []byte {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	return z.Bytes()
}

// The video tools are unpacked whole; a newer yt-dlp that updated itself is
// never put back to an older one; a damaged tool is refused.
func TestInstallTools(t *testing.T) {
	real := toolVersion
	defer func() { toolVersion = real }()
	pack := func(yt, ff string) fstest.MapFS {
		return fstest.MapFS{
			"p/tools/list.txt":      {Data: []byte("yt-dlp.exe 2026.12.12 " + fingerprint([]byte(yt)) + "\nffmpeg.exe 7.1 " + fingerprint([]byte(ff)) + "\n")},
			"p/tools/yt-dlp.exe.gz": {Data: packed(yt)}, "p/tools/ffmpeg.exe.gz": {Data: packed(ff)},
			"p/tools/README.txt": {Data: []byte("who made them")},
		}
	}
	dest := filepath.Join(t.TempDir(), "SwiftGet", "tools")
	has := func(name, want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(dest, name)); string(b) != want {
			t.Fatalf("%s is %q, want %q", name, b, want)
		}
	}
	if err := InstallTools(pack("yt1", "ff1"), "p/tools", dest); err != nil {
		t.Fatal(err)
	}
	has("yt-dlp.exe", "yt1")
	has("ffmpeg.exe", "ff1")
	has("README.txt", "who made them")

	toolVersion = func(string) string { return "2027.01.05" } // it updated itself
	if err := InstallTools(pack("yt2", "ff2"), "p/tools", dest); err != nil {
		t.Fatal(err)
	}
	has("yt-dlp.exe", "yt1")
	has("ffmpeg.exe", "ff2")

	for _, v := range []string{"2026.10.26", ""} { // older, or broken
		_ = os.WriteFile(filepath.Join(dest, "yt-dlp.exe"), []byte("old"), 0o755)
		toolVersion = func(string) string { return v }
		if err := InstallTools(pack("yt2", "ff2"), "p/tools", dest); err != nil {
			t.Fatal(err)
		}
		has("yt-dlp.exe", "yt2")
	}

	bad := pack("yt3", "ff3")
	bad["p/tools/ffmpeg.exe.gz"].Data = packed("changed")
	if InstallTools(bad, "p/tools", dest) == nil {
		t.Fatal("a damaged tool was accepted")
	}
	has("ffmpeg.exe", "ff2")
	if err := InstallTools(fstest.MapFS{}, "p/tools", dest); err != nil {
		t.Fatal("a setup program without tools must not fail", err)
	}
}
