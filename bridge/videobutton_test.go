package bridge

import (
	"errors"
	"strings"
	"testing"

	"swiftget/catcher"
	"swiftget/video"
)

// What is tried after the page itself: stream lists ("master" first, newest
// first), the video's own link, then video files; never anything but web links.
func TestButtonCandidates(t *testing.T) {
	got := candidates(catcher.VideoAsk{
		Page: "https://site.example/watch/1",
		Src:  "https://cdn.example/own.mp4",
		Streams: []string{
			"https://cdn.example/a/720.m3u8?t=1",
			"https://cdn.example/file.webm",
			"https://cdn.example/a/master.m3u8?t=1",
			"blob:https://site.example/xyz",
			"https://cdn.example/a/480.m3u8",
		},
	})
	want := []string{"https://site.example/watch/1", "https://cdn.example/a/master.m3u8?t=1", "https://cdn.example/a/480.m3u8",
		"https://cdn.example/a/720.m3u8?t=1", "https://cdn.example/own.mp4"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if c := candidates(catcher.VideoAsk{Page: "javascript:alert(1)", Src: "file:///c:/x.mp4"}); len(c) != 0 {
		t.Fatalf("not web links were tried: %q", c)
	}
}

func TestPageTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Cats in the garden - YouTube": "Cats in the garden",
		"Tea ceremony | Fake Tube":     "Tea ceremony",
		"Plain":                        "Plain",
		"  ":                           "Video",
	} {
		if got := pageTitle(in); got != want {
			t.Errorf("pageTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// Chrome's cookies become a cookies.txt yt-dlp reads; odd ones are left out.
func TestCookiesText(t *testing.T) {
	txt := video.CookiesText([]video.Cookie{
		{Domain: "site.example", HostOnly: true, Path: "/", Name: "a", Value: "1"},
		{Domain: ".example.com", Secure: true, Expires: 1999999999.5, Name: "b", Value: "2"},
		{Domain: "evil\texample", Name: "c", Value: "3"},
		{Domain: "site.example", HostOnly: true, Path: "/", Name: "a", Value: "again"},
	})
	want := "# Netscape HTTP Cookie File\nsite.example\tFALSE\t/\tFALSE\t0\ta\t1\n.example.com\tTRUE\t/\tTRUE\t1999999999\tb\t2\n"
	if txt != want {
		t.Fatalf("got\n%q\nwant\n%q", txt, want)
	}
	if video.CookiesText(nil) != "" {
		t.Fatal("no cookies should give no file")
	}
}

// On YouTube the sign-in is only used for videos that need it.
func TestYouTubeSignInOnlyWhenNeeded(t *testing.T) {
	for link, want := range map[string]bool{
		"https://www.youtube.com/watch?v=x": true, "https://youtu.be/x": true, "https://m.youtube.com/shorts/x": true,
		"https://notyoutube.com/watch": false, "https://vimeo.com/1": false,
	} {
		if isYouTube(link) != want {
			t.Errorf("isYouTube(%q) != %v", link, want)
		}
	}
	for msg, want := range map[string]bool{
		"This video is only for signed-in adults. Sign in to the site in Chrome, then use the Download button on the video.": true,
		"This video is only for paying members of the channel.":                                                              true,
		"This video is private: only people the owner chose can watch it.":                                                   true,
		"The video is not there any more (removed or the link is wrong).":                                                    false,
	} {
		if needsSignIn(errors.New(msg)) != want {
			t.Errorf("needsSignIn(%q) != %v", msg, want)
		}
	}
}
