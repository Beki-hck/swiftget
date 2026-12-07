package video

import (
	"context"
	"os"
	"testing"
	"time"
)

// A real YouTube channel (only with SWIFTGET_INTERNET=1: test.ps1 -Internet):
// its Videos and its playlists come as lists with ticks, never as one video.
func TestRealInternetChannel(t *testing.T) {
	if os.Getenv("SWIFTGET_INTERNET") != "1" {
		t.Skip("set SWIFTGET_INTERNET=1")
	}
	tools := Find()
	if tools.YtDlp == "" {
		t.Skip("no yt-dlp")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	info, err := tools.Look(ctx, "https://www.youtube.com/@NASA")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Channel {
		t.Fatal("not seen as a channel")
	}
	var videos, playlists int
	for _, e := range info.Entries {
		if !e.List {
			t.Fatalf("not a list: %+v", e)
		}
		if e.Title == "Videos" && len(e.Entries) > 10 {
			videos = len(e.Entries)
		}
		if e.Entries == nil {
			playlists++
		}
	}
	t.Logf("%s: %d lists, Videos has %d, %d playlists", info.Title, len(info.Entries), videos, playlists)
	if videos == 0 || playlists == 0 {
		t.Fatal("expected the Videos tab and some playlists")
	}
}
