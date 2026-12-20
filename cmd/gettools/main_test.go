package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Only a file with the right fingerprint gets into the setup program,
// wherever it comes from.
func TestOnlyTheRightFile(t *testing.T) {
	good := []byte("the real program")
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	w, _ := zw.Create("ffmpeg-7.1/bin/tool.exe")
	_, _ = w.Write(good)
	_ = zw.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tool.zip":
			_, _ = w.Write(z.Bytes())
		case "/tool.exe":
			_, _ = w.Write(good)
		case "/bad.exe":
			_, _ = w.Write([]byte("something else"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	wrongLocal := filepath.Join(dir, "tool.exe")
	_ = os.WriteFile(wrongLocal, []byte("an older one"), 0o644)
	for _, c := range []struct {
		path string
		ok   bool
	}{{"/tool.exe", true}, {"/tool.zip", true}, {"/bad.exe", false}, {"/gone.exe", false}} {
		out := filepath.Join(dir, "out"+strings.ReplaceAll(c.path, "/", "-"))
		err := write(out, []tool{{"tool.exe", "1", sum(good), srv.URL + c.path, wrongLocal}}, srv.Client())
		_, statErr := os.Stat(filepath.Join(out, "list.txt"))
		if (err == nil) != c.ok || (statErr == nil) != c.ok {
			t.Errorf("%s: %v (list %v)", c.path, err, statErr)
		}
	}
}
