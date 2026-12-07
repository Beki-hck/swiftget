package search

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"swiftget/video"
)

// ---------- videos (YouTube, through yt-dlp) ----------

// Videos searches YouTube with yt-dlp. Target makes what yt-dlp is asked
// (tests point it at a fake site's feed instead of YouTube).
type Videos struct {
	Tools  video.Tools
	Target func(words string) string
}

func (v *Videos) ID() string   { return "youtube" }
func (v *Videos) Name() string { return "YouTube" }

func (v *Videos) Search(ctx context.Context, words, cat string) ([]Result, error) {
	switch cat {
	case "games", "software", "books":
		return nil, nil // not something YouTube has
	}
	if v.Tools.YtDlp == "" {
		return nil, errors.New("Searching videos needs yt-dlp, which was not found.")
	}
	target := video.SearchQuery(words, 25)
	if v.Target != nil {
		target = v.Target(words)
	}
	found, err := v.Tools.SearchList(ctx, target, 25)
	if err != nil {
		return nil, err
	}
	out := make([]Result, 0, len(found))
	for _, f := range found {
		out = append(out, Result{Kind: KindVideo, Title: f.Title, Link: f.URL, Page: f.URL, Size: -1, Seeds: -1, Peers: -1,
			Duration: f.Duration, Uploader: f.Uploader, Views: f.Views, Thumb: f.Thumb, Live: f.Live})
	}
	return out, nil
}

// ---------- the Internet Archive (archive.org) ----------

// Archive searches the Internet Archive: films, music, books and software
// that may be shared freely. Each item comes as a torrent (the Archive's own
// servers send it, so it downloads even with nobody else sharing).
type Archive struct {
	Base   string // "https://archive.org" (tests use a fake one)
	Client *http.Client
}

func (a *Archive) ID() string   { return "archive" }
func (a *Archive) Name() string { return "Internet Archive" }

var archiveTypes = map[string]string{
	"all": "(movies OR audio OR texts OR software)", "movies": "movies", "tv": "movies", "anime": "movies",
	"music": "audio", "games": "software", "software": "software", "books": "texts",
}

// oneOf reads a field that is sometimes a word and sometimes a list of words.
type oneOf string

func (o *oneOf) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*o = oneOf(s)
		return nil
	}
	var l []string
	if json.Unmarshal(b, &l) == nil && len(l) > 0 {
		*o = oneOf(strings.Join(l, ", "))
		return nil
	}
	var n json.Number
	if json.Unmarshal(b, &n) == nil {
		*o = oneOf(n.String())
	}
	return nil
}

func (a *Archive) Search(ctx context.Context, words, cat string) ([]Result, error) {
	base := strings.TrimRight(a.Base, "/")
	if base == "" {
		base = "https://archive.org"
	}
	types, ok := archiveTypes[cat]
	if !ok {
		types = archiveTypes["all"]
	}
	// Words go in as plain words (no search tricks), so a quote or colon cannot break the search.
	clean := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`"():[]{}^~*?\/!+-&|`, r) {
			return ' '
		}
		return r
	}, words)
	if strings.TrimSpace(clean) == "" {
		return nil, nil
	}
	q := url.Values{}
	q.Set("q", "("+strings.Join(strings.Fields(clean), " ")+") AND mediatype:"+types)
	for _, f := range []string{"identifier", "title", "mediatype", "item_size", "creator", "date", "downloads"} {
		q.Add("fl[]", f)
	}
	q.Set("rows", "50")
	q.Set("output", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/advancedsearch.php?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SwiftGet (download manager)")
	cl := a.Client
	if cl == nil {
		cl = &http.Client{Timeout: 40 * time.Second}
	}
	resp, err := cl.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Could not reach the Internet Archive. Is the internet on?")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("The Internet Archive did not answer (" + resp.Status + "). Try again later.")
	}
	var body struct {
		Response struct {
			Docs []struct {
				ID        string  `json:"identifier"`
				Title     oneOf   `json:"title"`
				Type      oneOf   `json:"mediatype"`
				Size      float64 `json:"item_size"`
				Creator   oneOf   `json:"creator"`
				Date      oneOf   `json:"date"`
				Downloads float64 `json:"downloads"`
			} `json:"docs"`
		} `json:"response"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body); err != nil {
		return nil, errors.New("The Internet Archive gave an answer SwiftGet could not read.")
	}
	var out []Result
	for _, d := range body.Response.Docs {
		id := d.ID
		if id == "" || strings.ContainsAny(id, "/?#\\") {
			continue
		}
		size := int64(d.Size)
		if size <= 0 {
			size = -1
		}
		when := string(d.Date)
		if len(when) > 10 {
			when = when[:10]
		}
		esc := url.PathEscape(id)
		out = append(out, Result{Kind: KindTorrent, Title: string(d.Title), Uploader: string(d.Creator), When: when, Size: size,
			Seeds: -1, Peers: -1, Views: int64(d.Downloads),
			Link:  base + "/download/" + esc + "/" + esc + "_archive.torrent",
			Page:  base + "/details/" + esc,
			Thumb: base + "/services/img/" + esc})
	}
	return out, nil
}
