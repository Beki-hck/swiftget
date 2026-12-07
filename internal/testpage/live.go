package testpage

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A fake live stream: /video/live/Tea-Garden-Live.m3u8 never ends (no
// #EXT-X-ENDLIST); every 2 seconds a new 2-second piece appears, like a real
// live stream. It starts when first asked for. 60 seconds of pieces exist.
//
//	/video/live/Tea-Garden-Live.m3u8   the live list
//	/video/live/live<N>.ts              the pieces
//	/video/live-reset                   start the stream again from piece 0

const livePieces = 30

var (
	liveOnce  sync.Once
	liveErr   error
	liveMu    sync.Mutex
	liveStart time.Time
)

func makeLive() error {
	liveOnce.Do(func() {
		dir := filepath.Join(MediaDir, "live")
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("live%d.ts", livePieces-1))); err == nil {
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			liveErr = err
			return
		}
		b, err := exec.Command(FFmpeg, "-hide_banner", "-loglevel", "error", "-y",
			"-f", "lavfi", "-i", fmt.Sprintf("testsrc=duration=%d:size=320x240:rate=25", 2*livePieces),
			"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=660:duration=%d", 2*livePieces),
			"-c:v", "libx264", "-g", "50", "-keyint_min", "50", "-sc_threshold", "0", "-b:v", "200k", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-b:a", "64k", "-f", "hls", "-hls_time", "2", "-hls_list_size", "0",
			"-hls_segment_filename", filepath.Join(dir, "live%d.ts"), filepath.Join(dir, "all.m3u8")).CombinedOutput()
		if err != nil {
			liveErr = fmt.Errorf("ffmpeg live: %v %s", err, b)
		}
	})
	return liveErr
}

// serveLive answers the live stream's addresses (rest is after /video/).
func serveLive(w http.ResponseWriter, r *http.Request, rest string) bool {
	switch {
	case rest == "live-reset":
		liveMu.Lock()
		liveStart = time.Time{}
		liveMu.Unlock()
		return true
	case rest == "live/Tea-Garden-Live.m3u8":
		if err := makeLive(); err != nil {
			http.Error(w, err.Error(), 500)
			return true
		}
		liveMu.Lock()
		if liveStart.IsZero() {
			liveStart = time.Now()
		}
		n := int(time.Since(liveStart) / (2 * time.Second))
		liveMu.Unlock()
		if n > livePieces-3 {
			n = livePieces - 3
		}
		var b strings.Builder
		fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:%d\n", n)
		for i := n; i < n+3; i++ {
			fmt.Fprintf(&b, "#EXTINF:2.000000,\nlive%d.ts\n", i)
		}
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-cache")
		fmt.Fprint(w, b.String())
		return true
	case strings.HasPrefix(rest, "live/live") && strings.HasSuffix(rest, ".ts"):
		i, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rest, "live/live"), ".ts"))
		if err != nil || i < 0 || i >= livePieces {
			http.NotFound(w, r)
			return true
		}
		f, err := os.Open(filepath.Join(MediaDir, "live", fmt.Sprintf("live%d.ts", i)))
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		defer f.Close()
		w.Header().Set("Content-Type", "video/mp2t")
		http.ServeContent(w, r, "", startTime, f)
		return true
	}
	return false
}
