package testpage

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A fake video site (made with ffmpeg the first time it is asked for):
//
//	/video/Green-Tea.mpd   picture in 240p and 480p + sound, as separate streams (like YouTube)
//	/video/Oolong.mpd      the same, under another name
//	/video/Black-Tea.m3u8  picture and sound together, sent in 2-second pieces (yt-dlp downloads it itself)
//	/video/feed.xml        a playlist of the three
//	/video/missing.mpd     not there (404)
//	/video/files/<name>    the stream files (byte ranges work; /video/slow/files/ sends 400 KB/s)
//	/video/watch/plain.html    a page with a plain <video> (picture and sound in one file)
//	/video/watch/player.html   a player page that plays Black-Tea.m3u8 by script (only the tab's
//	                           requests show it: for the button's "what did this page play")
//	/video/members/watch.html  needs the sign-in cookie member=yes (page and film); else "Please sign in"
//	/video-hits            how often each stream file was asked for (JSON)
//
// Six seconds of a coloured test picture with a beep.

// MediaDir is where the made video files are kept.
var MediaDir = filepath.Join(os.TempDir(), "swiftget-testmedia")

// FFmpeg is the ffmpeg used to make them.
var FFmpeg = func() string {
	if p := os.Getenv("SWIFTGET_FFMPEG"); p != "" {
		return p
	}
	return `D:\Tools\ffmpeg\bin\ffmpeg.exe`
}()

var (
	mediaOnce sync.Once
	mediaErr  error
	hitMu     sync.Mutex
	hits      = map[string]int{}
)

// VideoHits is how often each stream file was asked for (from byte 0 or not).
func VideoHits() map[string]int {
	hitMu.Lock()
	defer hitMu.Unlock()
	out := map[string]int{}
	for k, v := range hits {
		out[k] = v
	}
	return out
}

// inPlace moves a finished file to where it belongs. Several test programs run
// at the same time and may make the same file: the one that is there stays.
func inPlace(tmp, out string) error {
	err := os.Rename(tmp, out)
	if err != nil {
		if _, e := os.Stat(out); e == nil {
			_ = os.Remove(tmp)
			return nil
		}
	}
	return err
}

// MakeMedia makes the video files (once).
func MakeMedia() error {
	mediaOnce.Do(func() {
		if err := os.MkdirAll(MediaDir, 0o755); err != nil {
			mediaErr = err
			return
		}
		own, err := os.MkdirTemp(MediaDir, "making-") // this program's own folder, then inPlace
		if err != nil {
			mediaErr = err
			return
		}
		defer os.RemoveAll(own)
		jobs := [][]string{
			{"v240.mp4", "-f", "lavfi", "-i", "testsrc=duration=6:size=320x240:rate=25", "-c:v", "libx264", "-b:v", "150k", "-pix_fmt", "yuv420p", "-movflags", "+faststart"},
			{"v480.mp4", "-f", "lavfi", "-i", "testsrc2=duration=6:size=640x480:rate=25", "-c:v", "libx264", "-b:v", "2500k", "-pix_fmt", "yuv420p", "-movflags", "+faststart"},
			{"a.m4a", "-f", "lavfi", "-i", "sine=frequency=440:duration=6", "-c:a", "aac", "-b:a", "96k"},
		}
		for _, j := range jobs {
			out := filepath.Join(MediaDir, j[0])
			if fi, err := os.Stat(out); err == nil && fi.Size() > 0 {
				continue
			}
			args := append([]string{"-hide_banner", "-loglevel", "error", "-y"}, j[1:]...)
			tmp := filepath.Join(own, j[0])
			if b, err := exec.Command(FFmpeg, append(args, tmp)...).CombinedOutput(); err != nil {
				mediaErr = fmt.Errorf("ffmpeg: %v %s", err, b)
				return
			}
			if mediaErr = inPlace(tmp, out); mediaErr != nil {
				return
			}
		}
		if _, err := os.Stat(filepath.Join(MediaDir, "both.mp4")); err != nil {
			b, err := exec.Command(FFmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", filepath.Join(MediaDir, "v240.mp4"),
				"-i", filepath.Join(MediaDir, "a.m4a"), "-c", "copy", "-movflags", "+faststart", filepath.Join(own, "both.mp4")).CombinedOutput()
			if err != nil {
				mediaErr = fmt.Errorf("ffmpeg both: %v %s", err, b)
				return
			}
			if mediaErr = inPlace(filepath.Join(own, "both.mp4"), filepath.Join(MediaDir, "both.mp4")); mediaErr != nil {
				return
			}
		}
		if _, err := os.Stat(filepath.Join(MediaDir, "Black-Tea.m3u8")); err != nil {
			b, err := exec.Command(FFmpeg, "-hide_banner", "-loglevel", "error", "-y", "-i", filepath.Join(MediaDir, "v240.mp4"),
				"-i", filepath.Join(MediaDir, "a.m4a"), "-c", "copy", "-f", "hls", "-hls_time", "2", "-hls_playlist_type", "vod",
				"-hls_segment_filename", filepath.Join(own, "seg%d.ts"), filepath.Join(own, "Black-Tea.m3u8")).CombinedOutput()
			if err != nil {
				mediaErr = fmt.Errorf("ffmpeg hls: %v %s", err, b)
				return
			}
			segs, _ := filepath.Glob(filepath.Join(own, "seg*.ts"))
			for _, f := range append(segs, filepath.Join(own, "Black-Tea.m3u8")) { // the list last: it says "all there"
				if mediaErr = inPlace(f, filepath.Join(MediaDir, filepath.Base(f))); mediaErr != nil {
					return
				}
			}
		}
	})
	return mediaErr
}

// MediaFile is the path of a made stream file.
func MediaFile(name string) string { return filepath.Join(MediaDir, name) }

const mpd = `<?xml version="1.0" encoding="UTF-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT6S" minBufferTime="PT2S" profiles="urn:mpeg:dash:profile:isoff-on-demand:2011">
 <Period>
  <AdaptationSet mimeType="video/mp4" contentType="video">
   <Representation id="v480" codecs="avc1.64001e" width="640" height="480" bandwidth="2500000"><BaseURL>%[1]sfiles/v480.mp4</BaseURL></Representation>
   <Representation id="v240" codecs="avc1.42c00d" width="320" height="240" bandwidth="150000"><BaseURL>%[1]sfiles/v240.mp4</BaseURL></Representation>
  </AdaptationSet>
  <AdaptationSet mimeType="audio/mp4" contentType="audio" lang="en">
   <Representation id="a1" codecs="mp4a.40.2" bandwidth="96000" audioSamplingRate="44100"><BaseURL>%[1]sfiles/a.m4a</BaseURL></Representation>
  </AdaptationSet>
 </Period>
</MPD>`

func serveVideo(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if p == "/video-hits" {
		w.Header().Set("Content-Type", "application/json")
		hitMu.Lock()
		fmt.Fprint(w, "{")
		first := true
		for k, v := range hits {
			if !first {
				fmt.Fprint(w, ",")
			}
			first = false
			fmt.Fprintf(w, "%q:%d", k, v)
		}
		fmt.Fprint(w, "}")
		hitMu.Unlock()
		return true
	}
	if !strings.HasPrefix(p, "/video/") {
		return false
	}
	if serveLive(w, r, strings.TrimPrefix(p, "/video/")) {
		return true
	}
	if err := MakeMedia(); err != nil {
		http.Error(w, err.Error(), 500)
		return true
	}
	slow := strings.HasPrefix(p, "/video/slow/")
	rest := strings.TrimPrefix(strings.TrimPrefix(p, "/video/slow/"), "/video/")
	host := "http://" + r.Host + "/video/"
	if slow {
		host += "slow/"
	}
	switch {
	case rest == "Green-Tea.mpd" || rest == "Oolong.mpd":
		w.Header().Set("Content-Type", "application/dash+xml")
		fmt.Fprintf(w, mpd, host)
	case rest == "feed.xml":
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Tea Videos</title><link>%[1]s</link>
<item><title>Green tea</title><link>%[1]sGreen-Tea.mpd</link><enclosure url="%[1]sGreen-Tea.mpd" type="application/dash+xml"/></item>
<item><title>Black tea</title><link>%[1]sBlack-Tea.m3u8</link><enclosure url="%[1]sBlack-Tea.m3u8" type="application/x-mpegURL"/></item>
<item><title>Oolong</title><link>%[1]sOolong.mpd</link><enclosure url="%[1]sOolong.mpd" type="application/dash+xml"/></item>
</channel></rss>`, host)
	case rest == "Black-Tea.m3u8" || strings.HasPrefix(rest, "seg"):
		f, err := os.Open(MediaFile(rest))
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		defer f.Close()
		if strings.HasSuffix(rest, ".m3u8") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		} else {
			w.Header().Set("Content-Type", "video/mp2t")
		}
		http.ServeContent(w, r, "", startTime, f)
	case rest == "watch/plain.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Garden walk - Fake Tube</title></head><body style="margin:0;background:#111">
<h1 style="color:#ddd;font:20px sans-serif;margin:12px">Garden walk</h1>
<video id="v" src="/video/files/both.mp4" width="640" height="360" controls style="background:#000;display:block;margin:12px"></video>
<button id="fs" onclick="document.getElementById('v').requestFullscreen()">Full screen</button>
<p style="color:#999;margin:12px">Below the video.</p></body></html>`)
	case rest == "watch/empty.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Empty</title></head><body><video width="640" height="360" style="background:#000"></video></body></html>`)
	case rest == "watch/player.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// The list's link is put together by the script, so only the tab's
		// requests show it (like real players, which build it from an API).
		fmt.Fprint(w, `<!doctype html><html><head><title>Tea ceremony | Fake Tube</title></head><body style="margin:0;background:#111">
<div style="position:relative;width:640px;height:360px;margin:12px"><video id="v" width="640" height="360" style="background:#000"></video>
<div id="cover" style="position:absolute;inset:0"></div></div>
<script>
var parts = ['', 'video', 'Black-Tea.m3' + 'u8'];
fetch(parts.join('/')).then(function (r) { return r.text(); }).then(function (t) { document.title = document.title; window.played = t.length; });
</script></body></html>`)
	case rest == "members/watch.html" || rest == "members/film.mp4":
		if c, err := r.Cookie("member"); err != nil || c.Value != "yes" {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `<html><body>Please sign in.</body></html>`)
			return true
		}
		if rest == "members/watch.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><html><head><title>Members film - Fake Tube</title></head><body style="margin:0">
<video src="/video/members/film.mp4" width="640" height="360" controls style="display:block;margin:12px;background:#000"></video></body></html>`)
			return true
		}
		hitMu.Lock()
		hits["members/film.mp4"]++
		hitMu.Unlock()
		f, err := os.Open(MediaFile("both.mp4"))
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		defer f.Close()
		http.ServeContent(w, r, "film.mp4", startTime, f)
	case strings.HasPrefix(rest, "files/"):
		name := strings.TrimPrefix(rest, "files/")
		if name != "v240.mp4" && name != "v480.mp4" && name != "a.m4a" && name != "both.mp4" {
			http.NotFound(w, r)
			return true
		}
		hitMu.Lock()
		hits[name]++
		hitMu.Unlock()
		f, err := os.Open(MediaFile(name))
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		defer f.Close()
		var ww http.ResponseWriter = w
		if slow {
			ww = &slowWriter{ResponseWriter: w}
		}
		http.ServeContent(ww, r, name, startTime, f)
	default:
		http.NotFound(w, r)
	}
	return true
}

// slowWriter sends about 400 KB a second.
type slowWriter struct{ http.ResponseWriter }

func (s *slowWriter) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		c := p
		if len(c) > 20<<10 {
			c = c[:20<<10]
		}
		k, err := s.ResponseWriter.Write(c)
		n += k
		if err != nil {
			return n, err
		}
		p = p[k:]
		time.Sleep(50 * time.Millisecond)
	}
	return n, nil
}
