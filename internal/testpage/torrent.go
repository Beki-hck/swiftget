package testpage

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
	"golang.org/x/time/rate"
)

// A fake torrent swarm on this computer (made the first time it is asked for):
//
//	/torrent/Tea-Quest.torrent  a "game": setup, data, language packs (FitGirl-style and in folders)
//	/torrent/Tea-Quest.magnet   its magnet link (text); the list of files comes from the sharer
//	/torrent/Tea-Film.torrent   one file
//	/torrent/Tea-Show.torrent   two short videos (WebM) shared SLOWLY by a second sharer, to watch while downloading
//	/torrent/sha/<name>/<path>  a file's SHA-256 (to check what was downloaded)
//	/announce                   the tracker: always answers with the one sharer
//
// The sharer sends about 3 MB a second, so a download takes a few seconds.

// TorrentFiles are the files of the "Tea Quest" game and their sizes.
var TorrentFiles = []struct {
	Path string
	Size int64
}{
	{"setup.exe", 1 << 20},
	{"Data/game.bin", 6 << 20},
	{"Data/textures.bin", 3 << 20},
	{"fg-selective-english.bin", 1 << 20},
	{"fg-selective-french.bin", 2 << 20},
	{"fg-selective-german.bin", 2 << 20},
	{"Languages/English/speech.pak", 1 << 20},
	{"Languages/Spanish/speech.pak", 2 << 20},
	{"_Redist/vcredist_x64.exe", 512 << 10},
	{"MD5/checksum.md5", 300},
}

var (
	torOnce  sync.Once
	torErr   error
	torInfos = map[string][]byte{} // name -> info bytes
	torSeed  *torrent.Client
	torPort  int
	torSlow  int // the slow sharer's port (Tea Show)
)

// SlowRate is how fast the slow sharer sends (bytes a second).
const SlowRate = 256 << 10

// makeShow makes the "Tea Show" videos with ffmpeg (once).
func makeShow(dir string) error {
	for i, d := range []struct{ name, src string }{{"Episode 1.webm", "testsrc2"}, {"Episode 2.webm", "testsrc"}} {
		out := filepath.Join(dir, "Tea Show", d.name)
		if _, err := os.Stat(out); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		tmp := fmt.Sprintf("%s.%d.tmp.webm", out, os.Getpid())
		b, err := exec.Command(FFmpeg, "-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", fmt.Sprintf("%s=duration=30:size=320x240:rate=25", d.src),
			"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:duration=30", 440+i*110),
			"-c:v", "libvpx-vp9", "-deadline", "realtime", "-cpu-used", "8", "-b:v", "400k",
			"-c:a", "libopus", "-b:a", "48k", tmp).CombinedOutput()
		if err != nil {
			return fmt.Errorf("ffmpeg: %v %s", err, b)
		}
		if err := inPlace(tmp, out); err != nil {
			return err
		}
	}
	return fill(filepath.Join(dir, "Tea Show", "notes.txt"), 2000)
}

func newSeeder(src string, rateBytes int) (*torrent.Client, error) {
	cfg := torrent.NewDefaultClientConfig()
	cfg.Slogger = slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg.ListenHost = func(string) string { return "127.0.0.1" }
	cfg.ListenPort = 0
	cfg.NoDHT, cfg.NoDefaultPortForwarding, cfg.DisableIPv6, cfg.DisableUTP = true, true, true, true
	cfg.LocalServiceDiscovery = nil
	cfg.Seed = true
	cfg.DataDir = src
	// Each sharer keeps its own list of finished pieces in memory (two would fight over one file).
	cfg.DefaultStorage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: src, PieceCompletion: storage.NewMapPieceCompletion(), UsePartFiles: g.Some(false)})
	cfg.UploadRateLimiter = rate.NewLimiter(rate.Limit(rateBytes), 64<<10)
	return torrent.NewClient(cfg)
}

func seedOn(cl *torrent.Client, src string, b []byte) error {
	mi := metainfo.MetaInfo{InfoBytes: b}
	st := storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: src, PieceCompletion: storage.NewMapPieceCompletion(), UsePartFiles: g.Some(false)})
	t, _ := cl.AddTorrentOpt(torrent.AddTorrentOpts{InfoHash: mi.HashInfoBytes(), InfoBytes: b, Storage: st})
	<-t.GotInfo()
	return t.VerifyData()
}

// TorrentSrc is where the sharer's files are.
func TorrentSrc() string { return filepath.Join(MediaDir, "torrent-src") }

func fill(path string, size int64) error {
	if fi, err := os.Stat(path); err == nil && fi.Size() == size {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(filepath.ToSlash(path)))
	r := rand.New(rand.NewSource(int64(h.Sum64())))
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, r, size)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return inPlace(tmp, path)
}

// MakeTorrents makes the files, their torrents, and starts the sharer (once).
func MakeTorrents() error {
	torOnce.Do(func() {
		src := TorrentSrc()
		for _, f := range TorrentFiles {
			if torErr = fill(filepath.Join(src, "Tea Quest", filepath.FromSlash(f.Path)), f.Size); torErr != nil {
				return
			}
		}
		if torErr = fill(filepath.Join(src, "Tea Film.mkv"), 2<<20+12345); torErr != nil {
			return
		}
		if torErr = makeShow(src); torErr != nil {
			return
		}
		for _, name := range []string{"Tea Quest", "Tea Film.mkv", "Tea Show"} {
			info := metainfo.Info{PieceLength: 64 << 10}
			if name != "Tea Show" {
				info.PieceLength = 256 << 10
			}
			if torErr = info.BuildFromFilePath(filepath.Join(src, name)); torErr != nil {
				return
			}
			b, err := bencode.Marshal(info)
			if err != nil {
				torErr = err
				return
			}
			torInfos[name] = b
		}
		cl, err := newSeeder(src, 3<<20)
		if err != nil {
			torErr = err
			return
		}
		slow, err := newSeeder(src, SlowRate)
		if err != nil {
			torErr = err
			return
		}
		for name, b := range torInfos {
			on := cl
			if name == "Tea Show" {
				on = slow
			}
			if torErr = seedOn(on, src, b); torErr != nil {
				return
			}
		}
		torSlow = slow.LocalPort()
		torSeed, torPort = cl, cl.LocalPort()
	})
	return torErr
}

// TorrentInfoHash is the info hash of a test torrent ("Tea Quest" or "Tea Film.mkv").
func TorrentInfoHash(name string) string {
	if MakeTorrents() != nil {
		return ""
	}
	mi := metainfo.MetaInfo{InfoBytes: torInfos[name]}
	return mi.HashInfoBytes().HexString()
}

func torrentFor(slug string) string {
	switch slug {
	case "Tea-Quest":
		return "Tea Quest"
	case "Tea-Film":
		return "Tea Film.mkv"
	case "Tea-Show":
		return "Tea Show"
	}
	return ""
}

func serveTorrent(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if p != "/announce" && !strings.HasPrefix(p, "/torrent/") {
		return false
	}
	if err := MakeTorrents(); err != nil {
		http.Error(w, err.Error(), 500)
		return true
	}
	announce := "http://" + r.Host + "/announce"
	switch {
	case p == "/announce":
		// The one sharer, in the short form trackers use (4 bytes address + 2 bytes port).
		peer := make([]byte, 6)
		copy(peer, net.ParseIP("127.0.0.1").To4())
		port := torPort
		show := metainfo.MetaInfo{InfoBytes: torInfos["Tea Show"]}
		if ih := show.HashInfoBytes(); r.URL.Query().Get("info_hash") == string(ih[:]) {
			port = torSlow // Tea Show is only with the slow sharer
		}
		binary.BigEndian.PutUint16(peer[4:], uint16(port))
		b, _ := bencode.Marshal(map[string]any{"interval": 30, "peers": string(peer)})
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(b)
	case strings.HasSuffix(p, ".torrent"):
		name := torrentFor(strings.TrimSuffix(strings.TrimPrefix(p, "/torrent/"), ".torrent"))
		if name == "" {
			http.NotFound(w, r)
			return true
		}
		mi := metainfo.MetaInfo{InfoBytes: torInfos[name], Announce: announce}
		var b bytes.Buffer
		_ = mi.Write(&b)
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.torrent"`, strings.TrimSuffix(filepath.Base(p), ".torrent")))
		_, _ = w.Write(b.Bytes())
	case strings.HasSuffix(p, ".magnet"):
		name := torrentFor(strings.TrimSuffix(strings.TrimPrefix(p, "/torrent/"), ".magnet"))
		if name == "" {
			http.NotFound(w, r)
			return true
		}
		mi := metainfo.MetaInfo{InfoBytes: torInfos[name]}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprintf(w, "magnet:?xt=urn:btih:%s&dn=%s&tr=%s", mi.HashInfoBytes().HexString(), url.QueryEscape(name), url.QueryEscape(announce))
	case strings.HasPrefix(p, "/torrent/sha/"):
		rel := strings.TrimPrefix(p, "/torrent/sha/")
		if strings.Contains(rel, "..") {
			http.NotFound(w, r)
			return true
		}
		f := filepath.Join(TorrentSrc(), filepath.FromSlash(rel))
		sum, err := shaFile(f)
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		fmt.Fprint(w, sum)
	case p == "/torrent/page.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		mi := metainfo.MetaInfo{InfoBytes: torInfos["Tea Quest"]}
		mag := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s&tr=%s", mi.HashInfoBytes().HexString(), url.QueryEscape("Tea Quest"), url.QueryEscape(announce))
		fmt.Fprintf(w, `<!doctype html><html><head><title>Tea Quest - Fake Repacks</title></head><body>
<h1>Tea Quest</h1><p><a id="magnet" href="%s">Download with magnet</a></p>
<p><a id="tfile" href="/torrent/Tea-Quest.torrent">Download the .torrent file</a></p></body></html>`, mag)
	default:
		http.NotFound(w, r)
	}
	return true
}

func shaFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
