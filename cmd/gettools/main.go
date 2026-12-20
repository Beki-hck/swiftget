// gettools puts yt-dlp and FFmpeg into the setup program's payload
// (cmd/setup/payload/tools), so videos work right after installing SwiftGet.
//
//	go run ./cmd/gettools
//
// The exact versions are fixed here by their SHA-256 fingerprints. A copy that
// is already on this computer is used when its fingerprint is right; otherwise
// the official file is downloaded. Anything else is refused.
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type tool struct {
	name, version, sha string // the .exe itself
	url                string // the .exe, or a .zip that has it
	local              string // where it may already be
}

// To move to a newer version: change version, sha and url, then run all checks.
var tools = []tool{
	{"yt-dlp.exe", "2026.12.12", "4ecf269cf8d492df9a1e5c8b52658a2b531bb18cb7739045229707fa3d8c76b6",
		"https://github.com/yt-dlp/yt-dlp/releases/download/2026.12.12/yt-dlp.exe", `D:\Tools\yt-dlp\yt-dlp.exe`},
	{"ffmpeg.exe", "7.1", "2ce797a0f88d7f067180338fb227f7b1928ea727bd9a4d7a1d022f7c52af71a3",
		"https://github.com/GyanD/codexffmpeg/releases/download/7.1/ffmpeg-7.1-essentials_build.zip", `D:\Tools\ffmpeg\bin\ffmpeg.exe`},
}

const about = `These two free programs come with SwiftGet for downloading videos. They are
separate programs, unchanged, made by other people:

yt-dlp.exe   https://github.com/yt-dlp/yt-dlp
             Its own code is in the public domain (The Unlicense). The .exe
             also holds parts under other licences, some of them GPL 3:
             https://github.com/yt-dlp/yt-dlp/blob/master/THIRD_PARTY_LICENSES.txt
             SwiftGet keeps it up to date from its official releases.

ffmpeg.exe   Version 7.1, "essentials" build from https://www.gyan.dev/ffmpeg/builds/
             Licence: GNU GPL version 3 (https://www.gnu.org/licenses/gpl-3.0.html)
             Source code: https://ffmpeg.org/releases/ffmpeg-7.1.tar.xz
             The build and the libraries in it: https://github.com/GyanD/codexffmpeg/releases/tag/7.1
`

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// get finds the right .exe here or downloads it, and checks its fingerprint.
func get(t tool, hc *http.Client) ([]byte, error) {
	if b, err := os.ReadFile(t.local); err == nil && sum(b) == t.sha {
		fmt.Println(t.name, t.version, "from", t.local)
		return b, nil
	}
	fmt.Println(t.name, t.version, "from", t.url)
	res, err := hc.Get(t.url)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", t.url, res.Status)
	}
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(t.url, ".zip") {
		if b, err = fromZip(b, t.name); err != nil {
			return nil, err
		}
	}
	if got := sum(b); got != t.sha {
		return nil, fmt.Errorf("%s has the wrong fingerprint: %s, want %s", t.name, got, t.sha)
	}
	return b, nil
}

func fromZip(b []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if path.Base(f.Name) == name {
			r, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer r.Close()
			return io.ReadAll(r)
		}
	}
	return nil, fmt.Errorf("%s is not in the zip", name)
}

// write makes <name>.gz for each tool, list.txt (name version fingerprint) and README.txt.
func write(dir string, ts []tool, hc *http.Client) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	list := ""
	for _, t := range ts {
		b, err := get(t, hc)
		if err != nil {
			return err
		}
		var z bytes.Buffer
		w, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
		if _, err := w.Write(b); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, t.name+".gz"), z.Bytes(), 0o644); err != nil {
			return err
		}
		fmt.Printf("  %.1f MB, packed %.1f MB\n", float64(len(b))/1e6, float64(z.Len())/1e6)
		list += t.name + " " + t.version + " " + t.sha + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "README.txt"), []byte(strings.ReplaceAll(about, "\n", "\r\n")), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "list.txt"), []byte(list), 0o644)
}

func main() {
	if err := write("cmd/setup/payload/tools", tools, &http.Client{Timeout: 30 * time.Minute}); err != nil {
		log.Fatal(err)
	}
}
