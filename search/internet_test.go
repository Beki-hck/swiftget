package search

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"swiftget/video"
)

// TestRealInternet searches the real YouTube and Internet Archive
// (only with SWIFTGET_INTERNET=1: test.ps1 -Internet).
func TestRealInternet(t *testing.T) {
	if os.Getenv("SWIFTGET_INTERNET") != "1" {
		t.Skip("set SWIFTGET_INTERNET=1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	ia, err := (&Archive{}).Search(ctx, "night of the living dead", "movies")
	if err != nil || len(ia) == 0 {
		t.Fatalf("archive: %v %d", err, len(ia))
	}
	if !strings.HasPrefix(ia[0].Link, "https://archive.org/download/") {
		t.Fatalf("archive link %q", ia[0].Link)
	}
	yt, err := (&Videos{Tools: video.Find()}).Search(ctx, "big buck bunny", "all")
	if err != nil || len(yt) < 5 || !strings.Contains(yt[0].Link, "youtube.com/watch?v=") || yt[0].Thumb == "" {
		t.Fatalf("youtube: %v %+v", err, yt)
	}
	t.Logf("archive: %q (%d found); youtube: %q (%d found)", ia[0].Title, len(ia), yt[0].Title, len(yt))
}
