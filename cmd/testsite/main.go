// testsite is a tiny fake website for the automatic window tests. It serves
// random files of a chosen size, with resume support, optionally slowed down
// per connection, and prints each file's SHA-256 so the test can check the
// download.
//
//	testsite -port 8765 -rate 262144
//	GET /file/<bytes>/<name>   e.g. /file/20971520/big.bin
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"swiftget/internal/testpage"
)

var (
	mu    sync.Mutex
	files = map[int64][]byte{}
)

func data(n int64) []byte {
	mu.Lock()
	defer mu.Unlock()
	if b, ok := files[n]; ok {
		return b
	}
	b := make([]byte, n)
	r := rand.New(rand.NewSource(n)) // same size = same bytes, so the test can predict them
	r.Read(b)
	files[n] = b
	return b
}

type slowWriter struct {
	http.ResponseWriter
	rate int
}

func (w slowWriter) Write(p []byte) (int, error) {
	if w.rate <= 0 {
		return w.ResponseWriter.Write(p)
	}
	total := 0
	step := w.rate / 20
	for len(p) > 0 {
		c := p
		if len(c) > step {
			c = c[:step]
		}
		n, err := w.ResponseWriter.Write(c)
		total += n
		if err != nil {
			return total, err
		}
		p = p[n:]
		time.Sleep(50 * time.Millisecond)
	}
	return total, nil
}

const pageHTML = `<!doctype html><html><head><title>Test downloads</title></head><body>
<h1>Test downloads</h1>
<ul>
<li><a id="big" href="/file/20971520/caught.bin">caught.bin (20 MB)</a></li>
<li><a id="second" href="/file/3145728/second.bin">second.bin (3 MB)</a></li>
<li><a id="private" href="/private/6291456/members-only.zip">members-only.zip (login needed)</a></li>
<li><a id="named" href="/get?n=1048576" download="Quarterly report.pdf">report (named by the page)</a></li>
<li><a id="plain" href="/file/2097152/chrome-kept.bin">chrome-kept.bin (2 MB)</a></li>
<li><a id="closed" href="/file/1048576/app-closed.bin">app-closed.bin (1 MB)</a></li>
<li><a id="ask" href="/file/2097152/holiday.mp4">holiday.mp4 (2 MB, asks where to save)</a></li>
<li><a id="article" href="/article">An article to grab</a></li>
<li><a id="refreshSlow" href="/file/12582912/refresh.bin?rate=65536">refresh.bin (12 MB, slow link)</a></li>
<li><a id="refreshFresh" href="/file/12582912/refresh.bin?fresh=1&wait=2500">refresh.bin (the same file, a fresh link)</a></li>
</ul></body></html>`

func main() {
	port := flag.Int("port", 8765, "port")
	rate := flag.Int("rate", 0, "bytes per second per connection (0 = full speed)")
	ftpAddr := flag.String("ftp", "", "fake FTP server address (\"\" = none)")
	flag.Parse()
	if *ftpAddr != "" {
		if _, err := testpage.ServeFTP(*ftpAddr, 0); err != nil {
			log.Fatal(err)
		}
	}

	// A news feed of a show: /feed-set?n=3 says how many episodes are out.
	var feedN atomic.Int32
	feedN.Store(2)
	http.HandleFunc("/feed-set", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		feedN.Store(int32(n))
	})
	http.HandleFunc("/feed/tea-show.xml", func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Tea Garden Show</title>`)
		for i := int(feedN.Load()); i >= 1; i-- {
			fmt.Fprintf(&b, `<item><title>Tea Garden Show S01E%02d 1080p</title><guid>tgs-%d</guid><enclosure url="http://%s/file/%d/Tea.Garden.Show.S01E%02d.1080p.mkv" type="video/x-matroska"/></item>`, i, i, r.Host, 50000+i, i)
		}
		b.WriteString(`</channel></rss>`)
		w.Header().Set("Content-Type", "application/rss+xml")
		fmt.Fprint(w, b.String())
	})

	http.HandleFunc("/file/", func(w http.ResponseWriter, r *http.Request) {
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/file/"), "/", 2)
		n, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || n < 0 || n > 1<<31 {
			http.NotFound(w, r)
			return
		}
		if ms, _ := strconv.Atoi(r.URL.Query().Get("wait")); ms > 0 && ms <= 10000 {
			time.Sleep(time.Duration(ms) * time.Millisecond) // a site that is slow to answer
		}
		b := data(n)
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, n))
		rt := *rate
		if q := r.URL.Query().Get("rate"); q != "" {
			rt, _ = strconv.Atoi(q)
		}
		http.ServeContent(slowWriter{w, rt}, r, "", time.Unix(1700000000, 0), bytes.NewReader(b))
	})
	http.HandleFunc("/sha/", func(w http.ResponseWriter, r *http.Request) {
		n, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/sha/"), 10, 64)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h := sha256.Sum256(data(n))
		fmt.Fprint(w, hex.EncodeToString(h[:]))
	})
	http.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })

	// For the browser-extension tests: a page of download links, a "login"
	// that sets a cookie, and a file only given to logged-in visitors who
	// came from the page (like many file hosts).
	// A page with files of every kind (the extension popup's "On this page").
	http.HandleFunc("/files-page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><title>Tea downloads</title><h1>Tea downloads</h1>
<p><a href="/about">About us</a> <a href="/file/2048/notes.pdf">Notes</a> <a href="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Tea+Film">Tea film (torrent)</a>
<a href="/file/2048/tea-film.mp4">Film</a> <a href="/file/2048/tea-song.mp3">Song</a> <a href="/file/4096/tea-pack.zip">Pack</a>
<a href="/file/4096/tea-setup.exe">Setup</a> <a href="/file/4096/tea-setup.exe">Setup again</a> <a href="/page">Another page</a></p>`)
	})
	http.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, pageHTML)
	})
	http.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "sg_session", Value: "letmein", Path: "/", HttpOnly: true})
		http.Redirect(w, r, "/page", http.StatusFound)
	})
	http.HandleFunc("/private/", func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("sg_session")
		if err != nil || c.Value != "letmein" || !strings.HasSuffix(r.Referer(), "/page") {
			http.Error(w, "log in first", http.StatusForbidden)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/private/"), "/", 2)
		n, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || n < 0 || n > 1<<31 || len(parts) < 2 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+parts[1]+`"`)
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(data(n)))
	})
	// A link without a file name in it: the name comes from <a download>.
	http.HandleFunc("/get", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.ParseInt(r.URL.Query().Get("n"), 10, 64)
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "", time.Unix(1700000000, 0), bytes.NewReader(data(n)))
	})
	// For "Grab from page": a realistic article, a page built by JavaScript,
	// and pictures of any size (see internal/testpage).
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !testpage.Serve(w, r) {
			http.NotFound(w, r)
		}
	})
	log.Printf("testsite on 127.0.0.1:%d", *port)
	log.Fatal(http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", *port), nil))
}
