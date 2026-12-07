package video

import "testing"

// What yt-dlp says for a YouTube channel (shape taken from a real channel,
// 7 Dec): its tabs come as lists with their videos inside. They used to be
// taken for single videos ("01 - <channel> - Videos.mp4", which never ended).
const channelJSON = `{"_type":"playlist","title":"Tea Channel","webpage_url":"https://www.youtube.com/@TeaChannel","uploader":"Tea Channel",
 "entries":[
  {"_type":"playlist","title":"Tea Channel - Videos","webpage_url":"https://www.youtube.com/@TeaChannel/videos","playlist_count":2,
   "entries":[{"_type":"url","ie_key":"Youtube","title":"Green tea","url":"https://www.youtube.com/watch?v=aaa","duration":60},
              {"_type":"url","ie_key":"Youtube","title":"Black tea","url":"https://www.youtube.com/watch?v=bbb","duration":90}]},
  {"_type":"playlist","title":"Tea Channel - Live","webpage_url":"https://www.youtube.com/@TeaChannel/streams","entries":[]},
  {"_type":"playlist","title":"Tea Channel - Shorts","webpage_url":"https://www.youtube.com/@TeaChannel/shorts",
   "entries":[{"_type":"url","ie_key":"Youtube","title":"Quick cup","url":"https://www.youtube.com/shorts/ccc"}]}
 ]}`

// Its playlists page: each playlist is a link, its videos are looked at later.
const playlistsJSON = `{"_type":"playlist","title":"Tea Channel - Playlists","webpage_url":"https://www.youtube.com/@TeaChannel/playlists",
 "entries":[{"_type":"url","ie_key":"YoutubeTab","title":"How to brew","url":"https://www.youtube.com/playlist?list=PL1"},
            {"_type":"url","ie_key":"YoutubeTab","title":"Tea farms","url":"https://www.youtube.com/playlist?list=PL2"}]}`

func TestChannelIsListsOfVideos(t *testing.T) {
	info, err := parseLook([]byte(channelJSON), "https://www.youtube.com/@TeaChannel")
	if err != nil {
		t.Fatal(err)
	}
	if !info.Channel || !info.Playlist {
		t.Fatalf("not seen as a channel: %+v", info)
	}
	if len(info.Entries) != 2 { // the empty Live tab is left out
		t.Fatalf("lists: %+v", info.Entries)
	}
	v := info.Entries[0]
	if !v.List || v.Title != "Videos" || v.URL != "https://www.youtube.com/@TeaChannel/videos" || v.Count != 2 || len(v.Entries) != 2 || v.Entries[1].Title != "Black tea" {
		t.Fatalf("Videos tab: %+v", v)
	}
	if info.Entries[1].Title != "Shorts" || info.Entries[1].Entries[0].URL != "https://www.youtube.com/shorts/ccc" {
		t.Fatalf("Shorts tab: %+v", info.Entries[1])
	}
	if channelRoot(info) != "https://www.youtube.com/@TeaChannel" {
		t.Fatalf("channel root: %q", channelRoot(info))
	}

	pl, err := parseLook([]byte(playlistsJSON), "https://www.youtube.com/@TeaChannel/playlists")
	if err != nil {
		t.Fatal(err)
	}
	if !pl.Channel || len(pl.Entries) != 2 || !pl.Entries[0].List || pl.Entries[0].Entries != nil || pl.Entries[1].Title != "Tea farms" {
		t.Fatalf("playlists: %+v", pl.Entries)
	}
	if channelRoot(pl) != "" {
		t.Fatal("the playlists page is not the channel itself")
	}
}

func TestListLink(t *testing.T) {
	for l, want := range map[string]bool{
		"https://www.youtube.com/@TeaChannel":           true,
		"https://www.youtube.com/@TeaChannel/videos":    true,
		"https://www.youtube.com/channel/UC123/streams": true,
		"https://www.youtube.com/playlist?list=PL1":     true,
		"https://m.youtube.com/@TeaChannel/shorts":      true,
		"https://www.youtube.com/watch?v=aaa&list=PL1":  false,
		"https://www.youtube.com/shorts/ccc":            false,
		"https://youtu.be/aaa":                          false,
		"https://example.com/@someone/videos":           false,
	} {
		if ListLink(l) != want {
			t.Errorf("ListLink(%q) = %v", l, !want)
		}
	}
}

// A plain playlist stays a plain list of videos.
func TestPlaylistStaysPlain(t *testing.T) {
	info, err := parseLook([]byte(`{"_type":"playlist","title":"Mix","entries":[{"_type":"url","ie_key":"Youtube","title":"One","url":"https://www.youtube.com/watch?v=a"}]}`), "https://www.youtube.com/playlist?list=PL9")
	if err != nil || info.Channel || len(info.Entries) != 1 || info.Entries[0].List {
		t.Fatalf("%+v %v", info, err)
	}
}
