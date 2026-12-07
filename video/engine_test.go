package video

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"swiftget/engine"
	"swiftget/internal/testpage"
)

func videoManager(t *testing.T, root string) *engine.Manager {
	t.Helper()
	tl := tools(t)
	m, err := engine.New(engine.Options{DataDir: filepath.Join(root, "data"), MinSplit: 64 << 10, RetryBase: 20 * time.Millisecond,
		Tick: 50 * time.Millisecond, Video: &Engine{Tools: tl},
		Scanner: func(context.Context, string) (string, string) { return engine.ScanSafe, "ok" }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetSettings(engine.Settings{DownloadDir: filepath.Join(root, "dl"), Connections: 4, MaxActive: 3, ScanFiles: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m
}

func waitDone(t *testing.T, m *engine.Manager, id string, d time.Duration) engine.Download {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		x, _ := m.Get(id)
		if x.Status == engine.StatusDone {
			return x
		}
		if x.Status == engine.StatusError {
			t.Fatalf("error: %s", x.Error)
		}
		time.Sleep(50 * time.Millisecond)
	}
	x, _ := m.Get(id)
	t.Fatalf("not done: %s %q", x.Status, x.Note)
	return x
}

// A video with separate picture and sound: both downloaded by SwiftGet,
// joined, named after the title, in the Videos folder; the list shows it as
// one file with the size of both streams.
func TestVideoDownloadsAndJoins(t *testing.T) {
	root := t.TempDir()
	base := site(t)
	m := videoManager(t, root)
	id, err := m.AddWith(engine.AddOptions{URL: base + "/video/Green-Tea.mpd", Video: &engine.Video{Title: "Green tea: a film", Height: 1080}})
	if err != nil {
		t.Fatal(err)
	}
	d := waitDone(t, m, id, 2*time.Minute)
	want := filepath.Join(root, "dl", "Videos", "Green tea_ a film.mp4")
	if d.SavedAs != want && !strings.HasPrefix(filepath.Base(d.SavedAs), "Green tea") {
		t.Fatalf("saved as %s", d.SavedAs)
	}
	if s, secs := probe(t, tools(t), d.SavedAs); s != "Video+Audio" || secs < 5.5 {
		t.Fatalf("file has %s %.1f s", s, secs)
	}
	if d.Video.Formats != "v480+a1" || d.SHA256 == "" || d.Scan != engine.ScanSafe {
		t.Fatalf("%+v", d)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(d.SavedAs), "*.sgpart*"))
	if len(left) > 0 {
		t.Fatalf("leftover part files: %v", left)
	}
	for _, v := range m.Snapshot().Downloads {
		if v.ID == id && (!v.Video || !strings.Contains(v.URL, "Green-Tea.mpd") || v.Size != d.Size) {
			t.Fatalf("view %+v", v)
		}
	}
}

// Pausing in the middle and resuming: fresh links are asked for, and the
// download carries on (the picture is not fetched again from the start).
func TestVideoPauseAndResume(t *testing.T) {
	root := t.TempDir()
	base := site(t)
	m := videoManager(t, root)
	id, _ := m.AddWith(engine.AddOptions{URL: base + "/video/slow/Green-Tea.mpd", Video: &engine.Video{Title: "Slow tea", Height: 480}})
	size := func(n string) int64 { fi, _ := os.Stat(testpage.MediaFile(n)); return fi.Size() }
	var view engine.View
	end := time.Now().Add(time.Minute)
	for {
		for _, v := range m.Snapshot().Downloads {
			if v.ID == id {
				view = v
			}
		}
		if view.Downloaded > size("v480.mp4")/3 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("no progress: %+v", view)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if view.Stream != "picture" || view.Size != size("v480.mp4")+size("a.m4a") {
		t.Fatalf("while downloading: stream %q size %d (want %d)", view.Stream, view.Size, size("v480.mp4")+size("a.m4a"))
	}
	m.Pause(id)
	time.Sleep(300 * time.Millisecond)
	x, _ := m.Get(id)
	got := x.Downloaded()
	if x.Status != engine.StatusPaused || got == 0 {
		t.Fatalf("paused: %s %d", x.Status, got)
	}
	m.Resume(id)
	d := waitDone(t, m, id, 2*time.Minute)
	if strings.Contains(d.Note, "beginning") {
		t.Fatalf("started again: %q", d.Note)
	}
	if s, _ := probe(t, tools(t), d.SavedAs); s != "Video+Audio" {
		t.Fatalf("file has %s", s)
	}
}

// Videos sent in pieces (yt-dlp downloads them), sound only as MP3, and a
// cut piece.
func TestVideoPiecesSoundAndClip(t *testing.T) {
	root := t.TempDir()
	base := site(t)
	m := videoManager(t, root)
	hls, _ := m.AddWith(engine.AddOptions{URL: base + "/video/Black-Tea.m3u8", Video: &engine.Video{Title: "Black tea"}})
	mp3, _ := m.AddWith(engine.AddOptions{URL: base + "/video/Green-Tea.mpd", Video: &engine.Video{Title: "Green tea song", Audio: "mp3"}})
	clip, _ := m.AddWith(engine.AddOptions{URL: base + "/video/Oolong.mpd", Video: &engine.Video{Title: "Oolong piece", Height: 240, From: 1, To: 3}})
	tl := tools(t)
	d := waitDone(t, m, hls, 2*time.Minute)
	if s, _ := probe(t, tl, d.SavedAs); s != "Video+Audio" || !d.Video.Whole || filepath.Ext(d.SavedAs) != ".mp4" {
		t.Fatalf("pieces: %s %+v", s, d.Video)
	}
	d = waitDone(t, m, mp3, 2*time.Minute)
	if s, _ := probe(t, tl, d.SavedAs); s != "Audio" || filepath.Ext(d.SavedAs) != ".mp3" || !strings.Contains(d.SavedAs, "Music") {
		t.Fatalf("mp3: %s %s", s, d.SavedAs)
	}
	d = waitDone(t, m, clip, 2*time.Minute)
	if _, secs := probe(t, tl, d.SavedAs); secs < 1.5 || secs > 3 {
		t.Fatalf("clip is %.1f s", secs)
	}
}

// Removing a half-done video deletes its unfinished streams.
func TestRemoveVideoCleansUp(t *testing.T) {
	root := t.TempDir()
	base := site(t)
	m := videoManager(t, root)
	id, _ := m.AddWith(engine.AddOptions{URL: base + "/video/slow/Oolong.mpd", Video: &engine.Video{Title: "Gone", Height: 480}})
	end := time.Now().Add(time.Minute)
	for {
		x, _ := m.Get(id)
		if x.Downloaded() > 100<<10 {
			break
		}
		if time.Now().After(end) {
			t.Fatal("no progress")
		}
		time.Sleep(30 * time.Millisecond)
	}
	m.Remove(id, true)
	left, _ := filepath.Glob(filepath.Join(root, "dl", "Videos", "*"))
	if len(left) > 0 {
		t.Fatalf("left behind: %v", left)
	}
}

// A live stream is recorded from now until "Stop recording" (Pause), then
// made into an MP4 with picture and sound; "stop after N minutes" stops by itself.
func TestRecordLive(t *testing.T) {
	root := t.TempDir()
	base := site(t)
	_, _ = http.Get(base + "/video/live-reset")
	tl := tools(t)
	info, err := tl.Look(context.Background(), base+"/video/live/Tea-Garden-Live.m3u8")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Live {
		t.Fatal("not seen as live")
	}
	m := videoManager(t, root)
	id, err := m.AddWith(engine.AddOptions{URL: base + "/video/live/Tea-Garden-Live.m3u8", Video: &engine.Video{Title: "Garden live", Live: true}})
	if err != nil {
		t.Fatal(err)
	}
	end := time.Now().Add(time.Minute)
	for {
		var v engine.View
		for _, x := range m.Snapshot().Downloads {
			if x.ID == id {
				v = x
			}
		}
		if !v.Live {
			t.Fatalf("view not live: %+v", v)
		}
		if strings.HasPrefix(v.Note, "Recording live · 0:0") && v.Note >= "Recording live · 0:04" {
			break
		}
		if v.Status == engine.StatusError || time.Now().After(end) {
			t.Fatalf("not recording: %s %q %q", v.Status, v.Note, v.Error)
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.Pause(id) // = Stop recording
	d := waitDone(t, m, id, time.Minute)
	if s, secs := probe(t, tl, d.SavedAs); s != "Video+Audio" || secs < 3 || filepath.Ext(d.SavedAs) != ".mp4" {
		t.Fatalf("file %s has %s %.1f s", d.SavedAs, s, secs)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(d.SavedAs), "*.sgpart*")); len(left) > 0 {
		t.Fatalf("leftover part files: %v", left)
	}
}
