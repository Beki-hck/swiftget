package video

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
	"swiftget/internal/testpage"
)

func tools(t *testing.T) Tools {
	t.Helper()
	tl := Find()
	if !tl.Ready() {
		t.Skip("yt-dlp or ffmpeg not found")
	}
	return tl
}

func site(t *testing.T) string {
	t.Helper()
	if err := testpage.MakeMedia(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !testpage.Serve(w, r) {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// What ffmpeg says about a file: its streams and length.
func probe(t *testing.T, tl Tools, file string) (streams string, seconds float64) {
	t.Helper()
	out, _ := exec.Command(tl.FFmpeg, "-hide_banner", "-i", file).CombinedOutput()
	s := string(out)
	var kinds []string
	for _, m := range regexp.MustCompile(`Stream #\d+:\d+[^:]*: (Video|Audio)`).FindAllStringSubmatch(s, -1) {
		kinds = append(kinds, m[1])
	}
	if m := regexp.MustCompile(`Duration: (\d+):(\d+):([\d.]+)`).FindStringSubmatch(s); m != nil {
		seconds, _ = ParseTime(m[1] + ":" + m[2] + ":" + m[3])
	}
	return strings.Join(kinds, "+"), seconds
}

func TestLookAtAVideoAndAPlaylist(t *testing.T) {
	tl, base := tools(t), site(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	info, err := tl.Look(ctx, base+"/video/Green-Tea.mpd")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range info.Choices {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, " ") != "480 240 mp3 m4a" || info.Playlist || info.Title != "Green-Tea" {
		t.Fatalf("info %+v choices %v", info, ids)
	}

	pl, err := tl.Look(ctx, base+"/video/feed.xml")
	if err != nil {
		t.Fatal(err)
	}
	if !pl.Playlist || pl.Title != "Tea Videos" || len(pl.Entries) != 3 || pl.Entries[1].Title != "Black tea" {
		t.Fatalf("playlist %+v", pl)
	}

	_, err = tl.Look(ctx, base+"/video/missing.mpd")
	if err == nil || strings.Contains(err.Error(), "ERROR") {
		t.Fatalf("a missing video: %v", err)
	}
	t.Logf("missing video says: %v", err)
}

func TestResolveJoinCutAndSound(t *testing.T) {
	tl, base := tools(t), site(t)
	e := &Engine{Tools: tl}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// Separate picture and sound: two direct links, the chosen height.
	links, err := e.Resolve(ctx, engine.Video{Page: base + "/video/Green-Tea.mpd", Height: 240})
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0].Kind != "video" || links[1].Kind != "audio" || !strings.HasSuffix(links[0].URL, "/v240.mp4") || links[0].Whole {
		t.Fatalf("links %+v", links)
	}
	best, _ := e.Resolve(ctx, engine.Video{Page: base + "/video/Green-Tea.mpd", Height: 1080})
	if len(best) != 2 || !strings.HasSuffix(best[0].URL, "/v480.mp4") {
		t.Fatalf("up to 1080p did not take the 480p picture: %+v", best)
	}
	// The same streams again when resuming.
	again, err := e.Resolve(ctx, engine.Video{Page: base + "/video/Green-Tea.mpd", Formats: "v240+a1"})
	if err != nil || len(again) != 2 || again[0].ID != "v240" {
		t.Fatalf("again %+v %v", again, err)
	}
	// Pieces only: yt-dlp downloads it itself.
	hls, err := e.Resolve(ctx, engine.Video{Page: base + "/video/Black-Tea.m3u8"})
	if err != nil || len(hls) != 1 || !hls[0].Whole {
		t.Fatalf("hls %+v %v", hls, err)
	}

	dir := t.TempDir()
	files := []string{testpage.MediaFile("v240.mp4"), testpage.MediaFile("a.m4a")}
	out, note, err := e.Finish(ctx, engine.Video{Page: base + "/video/Green-Tea.mpd"}, files, filepath.Join(dir, "Green tea"))
	if err != nil || note != "" || filepath.Ext(out) != ".mp4" {
		t.Fatalf("join: %s %q %v", out, note, err)
	}
	if s, secs := probe(t, tl, out); s != "Video+Audio" || secs < 5.5 {
		t.Fatalf("joined file has %s, %.1f s", s, secs)
	}
	// Only from 0:02 to 0:04.
	cut, _, err := e.Finish(ctx, engine.Video{From: 2, To: 4}, files, filepath.Join(dir, "piece"))
	if err != nil {
		t.Fatal(err)
	}
	if _, secs := probe(t, tl, cut); secs < 1.5 || secs > 3 {
		t.Fatalf("cut piece is %.1f s long", secs)
	}
	mp3, _, err := e.Finish(ctx, engine.Video{Audio: "mp3"}, []string{testpage.MediaFile("a.m4a")}, filepath.Join(dir, "song"))
	if err != nil || filepath.Ext(mp3) != ".mp3" {
		t.Fatalf("mp3 %s %v", mp3, err)
	}
	if s, _ := probe(t, tl, mp3); s != "Audio" {
		t.Fatalf("mp3 has %s", s)
	}

	// The whole-video way, with progress.
	var last int64
	whole := filepath.Join(dir, "black.mp4")
	if err := e.Fetch(ctx, engine.Video{Page: base + "/video/Black-Tea.m3u8"}, whole, func(done, total int64) { last = done }); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(whole); err != nil || last != fi.Size() {
		t.Fatalf("fetched %v, progress said %d", err, last)
	}
}

func TestTimesAndLinks(t *testing.T) {
	for in, want := range map[string]float64{"": 0, "95": 95, "1:20": 80, "01:02:03": 3723, "0:01.5": 1.5} {
		if got, err := ParseTime(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"1:75", "abc", "1:2:3:4", "-5"} {
		if _, err := ParseTime(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for link, want := range map[string]bool{
		"https://www.youtube.com/watch?v=x": true, "https://youtu.be/x": true, "https://m.youtube.com/watch?v=x": true,
		"https://vimeo.com/1": true, "https://example.com/a.m3u8": true, "https://example.com/file.zip": false,
		"https://notyoutube.com/x": false, "ftp://youtube.com/x": false,
	} {
		if IsVideoLink(link) != want {
			t.Errorf("%s: want %v", link, want)
		}
	}
	// Errors in plain words; the ones trying again cannot fix are final.
	if e := explain("ERROR: [youtube] abc: Private video. Sign in if you've been granted access"); !strings.Contains(e.Error(), "private") {
		t.Errorf("private: %v", e)
	}
	if e := explain("ERROR: [generic] Unable to download webpage: <urlopen error [Errno 11001] getaddrinfo failed>"); !strings.Contains(e.Error(), "internet") {
		t.Errorf("offline: %v", e)
	}
}

func TestSubtitleList(t *testing.T) {
	y := ytInfo{Language: "de",
		Subtitles: map[string][]map[string]any{"en": {{"name": "English"}}, "live_chat": {{}}, "fr": {{}}},
		AutoSubs:  map[string][]map[string]any{"de-orig": {{}}, "en": {{}}, "ja": {{}}}}
	var got []string
	for _, s := range subsOf(y) {
		got = append(got, s.Lang+"="+s.Name)
	}
	if strings.Join(got, ", ") != "en=English, fr=French, de-orig=German (automatic)" {
		t.Fatalf("subs: %v", got)
	}
}

// Sizes: what the site says, else about bitrate x length; picture + sound.
func TestChoiceSizes(t *testing.T) {
	y := ytInfo{Duration: 100, Formats: []ytFormat{
		{ID: "a", ACodec: "mp4a", VCodec: "none", TBR: 128}, // 1.6 MB from the bitrate
		{ID: "v1", VCodec: "avc1", ACodec: "none", Height: 720, Size: 10e6},
		{ID: "v2", VCodec: "avc1", ACodec: "none", Height: 1080, SizeApprox: 20e6},
		{ID: "v3", VCodec: "vp9", ACodec: "none", Height: 1080, Size: 15e6},
	}}
	c := choicesOf(y)
	if len(c) != 4 || c[0].ID != "1080" || c[0].Size != 21600000 || c[1].ID != "720" || c[1].Size != 11600000 || c[2].Size != 1600000 {
		t.Fatalf("%+v", c)
	}
}
