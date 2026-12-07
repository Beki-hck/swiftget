package bridge

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A followed feed: the first look only remembers; later new items whose title
// has the words are downloaded (in the feed's group); others are skipped.
func TestFeedsDownloadNewEpisodes(t *testing.T) {
	var n atomic.Int32
	n.Store(2)
	data := bytes.Repeat([]byte("episode-"), 4000)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/ep/") {
			http.ServeContent(w, r, "x.mkv", time.Time{}, bytes.NewReader(data))
			return
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Tea Show</title>`)
		for i := int(n.Load()); i >= 1; i-- { // newest first, like real feeds
			q := "1080p"
			if i == 4 {
				q = "720p"
			}
			fmt.Fprintf(&b, `<item><title>Tea Show S01E%02d %s</title><guid>ep%d</guid><enclosure url="%s/ep/Tea.Show.S01E%02d.%s.mkv" type="video/x-matroska"/></item>`, i, q, i, srv.URL, i, q)
		}
		b.WriteString(`</channel></rss>`)
		w.Header().Set("Content-Type", "application/rss+xml")
		w.Write([]byte(b.String()))
	}))
	defer srv.Close()
	a, m := newTestApp(t)
	s := m.Settings()
	s.AskWhere = false
	_, _ = m.SetSettings(s)

	if _, err := a.AddFeed(srv.URL+"/ep/not-a-feed.mkv", "", ""); err == nil {
		t.Fatal("a page that is not a feed must be refused")
	}
	f, err := a.AddFeed(srv.URL+"/feed.xml", "1080p", "")
	if err != nil || f.Name != "Tea Show" || !f.On || f.Every != 60 {
		t.Fatalf("AddFeed %+v %v", f, err)
	}
	if _, err := a.AddFeed(srv.URL+"/feed.xml", "", ""); err == nil {
		t.Fatal("the same feed twice must be refused")
	}
	if got, _ := a.LookFeed(f.ID); got != 0 || len(m.Snapshot().Downloads) != 0 {
		t.Fatal("the episodes there before must not be downloaded")
	}
	n.Store(4) // episode 3 (1080p) and 4 (720p) come out
	got, err := a.LookFeed(f.ID)
	if err != nil || got != 1 {
		t.Fatalf("LookFeed got %d %v", got, err)
	}
	ds := m.Snapshot().Downloads
	if len(ds) != 1 || !strings.Contains(ds[0].URL, "S01E03.1080p") || ds[0].Set != "Tea Show" {
		t.Fatalf("downloads %+v", ds)
	}
	if got, _ := a.LookFeed(f.ID); got != 0 {
		t.Fatal("an item must be downloaded only once")
	}
	items, err := a.FeedItems(f.ID)
	if err != nil || len(items) != 4 || items[0].Match || !items[1].Match || !items[0].Seen || items[0].Kind != "file" {
		t.Fatalf("items %+v %v", items, err)
	}
	// By hand: the 720p one.
	if err := a.GetFeedItem(f.ID, items[0].Link, items[0].Title); err != nil {
		t.Fatal(err)
	}
	// In the background, when due.
	FeedMinute, FeedsEvery = 10*time.Millisecond, 20*time.Millisecond
	defer func() { FeedMinute, FeedsEvery = time.Minute, 30*time.Second }()
	if err := a.SetFeed(f.ID, "", "", 15, true); err != nil {
		t.Fatal(err)
	}
	stop := StartFeeds(a)
	defer stop()
	n.Store(5)
	waitTrue(t, "episode 5 downloaded in the background", func() bool {
		for _, d := range m.Snapshot().Downloads {
			if strings.Contains(d.URL, "S01E05") {
				return true
			}
		}
		return false
	})
	if fs := a.Feeds(); len(fs) != 1 || fs[0].Got < 2 || fs[0].Seen != nil {
		t.Fatalf("feeds %+v", fs)
	}
	if err := a.RemoveFeed(f.ID); err != nil || len(a.Feeds()) != 0 {
		t.Fatal("remove", err)
	}
}

func TestFeedItemLinks(t *testing.T) {
	cases := []struct{ xml, want string }{
		{`<item><title>a</title><link>https://x.org/a</link><torrent xmlns="t"><magnetURI>magnet:?xt=urn:btih:abc</magnetURI></torrent></item>`, "magnet:?xt=urn:btih:abc"},
		{`<item><title>a</title><link>https://x.org/a</link><attr name="magneturl" value="magnet:?xt=urn:btih:def"/></item>`, "magnet:?xt=urn:btih:def"},
		{`<item><title>a</title><link>https://x.org/page</link><enclosure url="https://x.org/a.torrent" type="application/x-bittorrent"/></item>`, "https://x.org/a.torrent"},
		{`<item><title>a</title><link>https://x.org/file.zip</link></item>`, "https://x.org/file.zip"},
		{`<entry><title>v</title><id>yt:video:1</id><link rel="alternate" href="https://www.youtube.com/watch?v=abc"/></entry>`, "https://www.youtube.com/watch?v=abc"},
	}
	for _, c := range cases {
		var it rawItem
		if err := xml.Unmarshal([]byte(c.xml), &it); err != nil {
			t.Fatal(err)
		}
		if got := it.pick(); got != c.want {
			t.Fatalf("%s -> %q, want %q", c.xml, got, c.want)
		}
	}
	if !wordsMatch("1080p -hevc", "Show S01E01 1080p x264") || wordsMatch("1080p -hevc", "Show 1080p HEVC") || wordsMatch("1080p", "Show 720p") {
		t.Fatal("wordsMatch")
	}
	if kindOf("https://www.youtube.com/watch?v=abc") != "video" || kindOf("magnet:?xt=urn:btih:a") != "torrent" {
		t.Fatal("kindOf")
	}
}
