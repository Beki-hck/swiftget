package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestRealInternetSites downloads small files from many kinds of real sites
// with the real engine and compares each with a plain one-connection
// download of the same link. Only with SWIFTGET_INTERNET=1 (test.ps1
// -Internet). A site that is down for the plain download too is skipped.
func TestRealInternetSites(t *testing.T) {
	if os.Getenv("SWIFTGET_INTERNET") == "" {
		t.Skip("needs the internet")
	}
	sites := []struct{ kind, url string }{
		{"GitHub release (redirect to a signed link)", "https://github.com/BurntSushi/ripgrep/releases/download/14.1.1/ripgrep-14.1.1-x86_64-pc-windows-msvc.zip"},
		{"GitHub source zip (made on the spot, no size)", "https://codeload.github.com/BurntSushi/toml/zip/refs/tags/v1.4.0"},
		{"GitHub raw text (packed by the server)", "https://raw.githubusercontent.com/golang/go/refs/tags/go1.22.0/src/fmt/print.go"},
		{"Python.org", "https://www.python.org/ftp/python/3.12.0/python-3.12.0-embed-amd64.zip"},
		{"PyPI", "https://files.pythonhosted.org/packages/source/r/requests/requests-2.31.0.tar.gz"},
		{"npm", "https://registry.npmjs.org/typescript/-/typescript-5.0.4.tgz"},
		{"Internet Archive (redirect to a mirror)", "https://archive.org/download/alice_in_wonderland_librivox/wonderland_ch_01_64kb.mp3"},
		{"SourceForge (chain of redirects)", "https://downloads.sourceforge.net/project/sevenzip/7-Zip/23.01/7z2301-x64.exe"},
		{"arXiv PDF", "https://arxiv.org/pdf/1706.03762v7"},
		{"Wikimedia picture", "https://upload.wikimedia.org/wikipedia/commons/a/a9/Example.jpg"},
		{"W3C small PDF", "https://www.w3.org/WAI/ER/tests/xhtml/testfiles/resources/pdf/dummy.pdf"},
		{"Gutenberg book", "https://www.gutenberg.org/files/11/11-0.txt"},
		{"kernel.org", "https://cdn.kernel.org/pub/linux/kernel/v1.0/linux-1.0.tar.gz"},
		{"VideoLAN mirror", "https://get.videolan.org/vlc/3.0.20/SHA256SUM"},
		{"Hugging Face", "https://huggingface.co/bert-base-uncased/resolve/main/vocab.txt"},
		{"jsDelivr", "https://cdn.jsdelivr.net/npm/three@0.150.0/build/three.min.js"},
		{"putty.org (small server)", "https://the.earth.li/~sgtatham/putty/0.80/w64/putty.exe"},
		{"Google Drive style redirect host", "https://dl.google.com/android/repository/platform-tools_r34.0.5-windows.zip"},
		{"httpbin (parts, small)", "https://httpbin.org/range/200000"},
		{"GitLab source zip", "https://gitlab.com/gitlab-org/release-cli/-/archive/v0.16.0/release-cli-v0.16.0.zip"},
		{"Mozilla redirect", "https://download.mozilla.org/?product=firefox-stub&os=win&lang=en-US"},
		{"Project page behind Cloudflare", "https://cdnjs.cloudflare.com/ajax/libs/jquery/3.7.1/jquery.min.js"},
		{"Debian mirror", "https://deb.debian.org/debian/pool/main/h/hello/hello_2.10-3_amd64.deb"},
		{"Microsoft short link", "https://aka.ms/vs/17/release/vc_redist.x86.exe"},
	}
	root := t.TempDir()
	m, err := New(Options{DataDir: filepath.Join(root, "data"), Scanner: fakeScan}) // waiting times as in the app
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if _, err := m.SetSettings(Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 14, MaxActive: 4}); err != nil {
		t.Fatal(err)
	}
	plain := &http.Client{Timeout: 3 * time.Minute, Transport: &http.Transport{DisableCompression: true, Proxy: http.ProxyFromEnvironment}}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	only := os.Getenv("SWIFTGET_SITES") // "1/3" = the first of three groups, to run them side by side
	for i, s := range sites {
		var part, of int
		if n, _ := fmt.Sscanf(only, "%d/%d", &part, &of); n == 2 && of > 0 && i%of != part-1 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			req, _ := http.NewRequest("GET", s.url, nil)
			req.Header.Set("User-Agent", ownName)
			req.Header.Set("Accept-Encoding", "identity")
			r, err := plain.Do(req)
			if err != nil {
				t.Logf("SKIP %s: the plain download fails too: %v", s.kind, err)
				return
			}
			h := sha256.New()
			n, err := io.Copy(h, r.Body)
			r.Body.Close()
			if err != nil || r.StatusCode != 200 {
				t.Logf("SKIP %s: the plain download fails too: %d %v", s.kind, r.StatusCode, err)
				return
			}
			id, err := m.Add(s.url)
			if err != nil {
				t.Errorf("FAIL %s: %v", s.kind, err)
				return
			}
			start := time.Now()
			d, _ := m.Wait(id, 4*time.Minute)
			if d.Status != StatusDone {
				t.Errorf("FAIL %s: %s, %q", s.kind, d.Status, d.Error)
				return
			}
			if d.SHA256 != hex.EncodeToString(h.Sum(nil)) {
				t.Errorf("FAIL %s: not the same file (%d bytes, plain %d)", s.kind, d.Size, n)
				return
			}
			t.Logf("ok   %s: %q %s, %d parts, %d retries, %s %s", s.kind, d.FileName, sizeLog(d.Size), len(d.Segments), d.Retries, time.Since(start).Round(time.Second), d.Note)
		}()
	}
	wg.Wait()
}
