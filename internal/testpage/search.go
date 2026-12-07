package testpage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"

	"github.com/anacrolix/torrent/metainfo"
)

// Fake places to search (for the in-app Search):
//
//	/ia/advancedsearch.php?q=...        a fake Internet Archive search (JSON like the real one)
//	/ia/download/<id>/<id>_archive.torrent  its torrents (Tea Film, Tea Show)
//	/ia/services/img/<id>               a small picture
//	/vsearch.xml?q=...             a feed of the fake videos whose titles match (yt-dlp reads it)
//	/plugins/teatracker.py              a qBittorrent search plugin for the fake tracker below
//	/plugins/broken.py                  a plugin that is not one
//	/tracker/search?q=...               the fake tracker's results page
//	/tracker/get/<slug>                 a .torrent behind a link without .torrent (the plugin's download_torrent fetches it)

var iaItems = []struct{ ID, Title, Type, Torrent string }{
	{"tea-film-1950", "Tea Film (1950, public domain)", "movies", "Tea Film.mkv"},
	{"tea-show-tapes", "Tea Show tapes", "movies", "Tea Show"},
	{"tea-songs", "Old tea songs", "audio", ""},
}

func matches(title, q string) bool {
	t := strings.ToLower(title)
	for _, w := range strings.Fields(strings.ToLower(q)) {
		if !strings.Contains(t, w) {
			return false
		}
	}
	return true
}

func torrentBytes(name, announce string) []byte {
	mi := metainfo.MetaInfo{InfoBytes: torInfos[name], Announce: announce}
	var b bytes.Buffer
	_ = mi.Write(&b)
	return b.Bytes()
}

func serveSearch(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	base := "http://" + r.Host
	switch {
	case p == "/ia/advancedsearch.php":
		// q looks like "(tea film) AND mediatype:movies"
		q := r.URL.Query().Get("q")
		words, kinds, _ := strings.Cut(q, ") AND mediatype:")
		words = strings.TrimPrefix(words, "(")
		docs := []map[string]any{}
		for _, it := range iaItems {
			if matches(it.Title, words) && strings.Contains(kinds, it.Type) {
				docs = append(docs, map[string]any{"identifier": it.ID, "title": it.Title, "mediatype": it.Type,
					"item_size": 6 << 20, "creator": []string{"Tea Archive"}, "date": "1950-01-01T00:00:00Z", "downloads": 1234})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"numFound": len(docs), "docs": docs}})
	case strings.HasPrefix(p, "/ia/download/"):
		if err := MakeTorrents(); err != nil {
			http.Error(w, err.Error(), 500)
			return true
		}
		for _, it := range iaItems {
			if it.Torrent != "" && p == "/ia/download/"+it.ID+"/"+it.ID+"_archive.torrent" {
				w.Header().Set("Content-Type", "application/x-bittorrent")
				_, _ = w.Write(torrentBytes(it.Torrent, base+"/announce"))
				return true
			}
		}
		http.NotFound(w, r)
	case strings.HasPrefix(p, "/ia/services/img/"):
		b, ct, _ := Image("/img/320x180/item.png")
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(b)
	case p == "/vsearch.xml":
		q := r.URL.Query().Get("q")
		var items strings.Builder
		for _, v := range [][2]string{{"Green tea", "Green-Tea.mpd"}, {"Black tea", "Black-Tea.m3u8"}, {"Oolong tea", "Oolong.mpd"}} {
			if matches(v[0], q) {
				fmt.Fprintf(&items, `<item><title>%s</title><link>%s/video/%s</link><enclosure url="%s/video/%s" type="video/mp4"/></item>`, v[0], base, v[1], base, v[1])
			}
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprintf(w, `<?xml version="1.0"?><rss version="2.0"><channel><title>Search</title><link>%s/video/</link>%s</channel></rss>`, base, items.String())
	case p == "/plugins/teatracker.py":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, strings.ReplaceAll(teaPlugin, "BASE", base))
	case p == "/plugins/broken.py":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, "print('hello')\n")
	case p == "/tracker/search":
		if err := MakeTorrents(); err != nil {
			http.Error(w, err.Error(), 500)
			return true
		}
		q := r.URL.Query().Get("q")
		mi := metainfo.MetaInfo{InfoBytes: torInfos["Tea Quest"]}
		mag := fmt.Sprintf("magnet:?xt=urn:btih:%s&dn=%s&tr=%s", mi.HashInfoBytes().HexString(), url.QueryEscape("Tea Quest"), url.QueryEscape(base+"/announce"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var b strings.Builder
		b.WriteString("<table>")
		for _, row := range [][5]string{
			{"Tea Quest (game, FitGirl-style)", mag, "18.5 MB", "42", "3"},
			{"Tea Film 1080p", base + "/tracker/get/tea-film", "6 MB", "7", "1"},
		} {
			if matches(row[0], q) {
				fmt.Fprintf(&b, `<tr><td class="n">%s</td><td class="l">%s</td><td class="s">%s</td><td class="se">%s</td><td class="le">%s</td></tr>`,
					html.EscapeString(row[0]), html.EscapeString(row[1]), row[2], row[3], row[4])
			}
		}
		b.WriteString("</table>")
		fmt.Fprint(w, b.String())
	case p == "/tracker/get/tea-film":
		if err := MakeTorrents(); err != nil {
			http.Error(w, err.Error(), 500)
			return true
		}
		if r.Header.Get("Referer") == "" { // only the plugin's own download (it sends where it came from)
			http.Error(w, "use the plugin", http.StatusForbidden)
			return true
		}
		w.Header().Set("Content-Type", "application/x-bittorrent")
		_, _ = w.Write(torrentBytes("Tea Film.mkv", base+"/announce"))
	default:
		return false
	}
	return true
}

const teaPlugin = `#VERSION: 1.0
# A qBittorrent search plugin for the fake Tea Tracker (SwiftGet tests).
import re
from html import unescape
from helpers import retrieve_url, download_file
from novaprinter import prettyPrinter


class teatracker(object):
    url = 'BASE'
    name = 'Tea Tracker'
    supported_categories = {'all': '0', 'games': '1', 'movies': '2'}

    def download_torrent(self, info):
        print(download_file(info, referer=self.url))

    def search(self, what, cat='all'):
        page = retrieve_url(self.url + '/tracker/search?q=' + what, unescape_html_entities=False)
        for m in re.finditer(r'<td class="n">(.*?)</td><td class="l">(.*?)</td><td class="s">(.*?)</td><td class="se">(.*?)</td><td class="le">(.*?)</td>', page):
            prettyPrinter({'name': unescape(m.group(1)), 'link': unescape(m.group(2)), 'size': m.group(3),
                           'seeds': m.group(4), 'leech': m.group(5), 'engine_url': self.url,
                           'desc_link': self.url + '/tracker/search?q=' + what, 'pub_date': 1700000000})
`
