// Package testpage is a realistic web page for the automatic tests of "Grab
// from page": a site menu, a cookie banner, an article with headings, lists,
// a quote, a table, code, pictures (a small one that links to a big one, and
// a WebP one), a video, documents and other files, a sidebar ad and a footer.
// Both the grab tests and the fake website (cmd/testsite) serve it.
package testpage

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
)

//go:embed beans.webp
var beansWebP []byte

// Article is the page. Links are relative, so it works on any address.
const Article = `<!doctype html><html lang="en"><head><meta charset="utf-8">
<title>Coffee Growing Guide | Farm Notes</title>
<meta property="og:image" content="/img/1200x630/share-card.jpg">
<script>var tracking = 1;</script><script src="/app.js"></script><style>body { color: #333 }</style></head>
<body>
<div class="cookie-banner">We use cookies to improve this site. <button>Accept</button></div>
<header class="site-header"><a href="/"><img src="/img/120x40/site-logo.png" alt="Farm Notes"></a>
<nav><ul><li><a href="/">Home</a></li><li><a href="/about">About us</a></li><li><a href="https://partner.example.org/shop">Partner shop</a></li></ul></nav></header>
<main>
<article>
<header><h1>Coffee Growing Guide</h1><p class="byline">By Almaz T. · 3 December 2026</p></header>
<p>Ethiopia is the <b>birthplace</b> of coffee. This guide explains how to grow it at home, with <a href="/varieties">a list of varieties</a> to choose from.</p>
<figure><a href="/img/1600x1000/farm-full.jpg"><img src="/img/400x250/farm-small.jpg" alt="Coffee farm in Sidama" width="400" height="250"></a><figcaption>A coffee farm in Sidama.</figcaption></figure>
<h2>What you need</h2>
<ul><li>Good soil</li><li>Shade trees<ul><li>Banana</li><li>Acacia</li></ul></li><li>Water</li></ul>
<h2>Steps</h2>
<ol><li>Plant the seeds.</li><li>Water every <em>two</em> days.</li><li>Wait three years.</li></ol>
<blockquote><p>Coffee is a gift from the highlands.</p></blockquote>
<h3>Yield by region</h3>
<table><caption>Yield by region</caption><thead><tr><th>Region</th><th>Tonnes</th><th>Code</th></tr></thead><tbody>
<tr><td>Sidama</td><td>1,250</td><td>007</td></tr><tr><td>Yirgacheffe</td><td>980.5</td><td>012</td></tr><tr><td>Harar</td><td>640</td><td>033</td></tr></tbody></table>
<p>Watering schedule:</p>
<pre>Mon  water
Thu  water</pre>
<img src="/img/300x200/beans.webp" alt="Roasted beans">
<p>Download the <a href="/file/65536/coffee-guide.pdf">full guide (PDF)</a> or the <a href="/file/32768/planting-calendar.xlsx">planting calendar</a>.</p>
<video controls poster="/img/640x360/poster.jpg"><source src="/file/131072/harvest.mp4" type="video/mp4"></video>
<p><a href="/file/98304/photos.zip">All photos (ZIP)</a></p>
<div class="share-buttons"><a href="https://social.example.net/share?u=coffee">Share this</a></div>
</article>
</main>
<aside class="sidebar"><h3>Popular</h3><a href="/popular-1">A popular post</a><img src="/img/300x250/ad-banner.jpg" class="ad"></aside>
<footer class="site-footer"><p>© Farm Notes. All rights reserved.</p><a href="/privacy">Privacy</a></footer>
<img src="/img/1x1/pixel.gif" width="1" height="1">
</body></html>`

// JSPage builds its text in the browser: a plain read finds almost nothing.
const JSPage = `<!doctype html><html><head><meta charset="utf-8"><title>Built in the browser</title>
<script>document.addEventListener('DOMContentLoaded', function () {
  var m = document.getElementById('app');
  m.innerHTML = '<h1>Built by JavaScript</h1><p>This paragraph was written by a script after the page loaded, ' +
    'like many modern sites do. Only a real browser sees it.</p><p><a href="/file/4096/js-made.pdf">A file the script linked</a></p>';
});</script><script>var a = 1;</script><script>var b = 2;</script></head>
<body><div id="app">Loading…</div></body></html>`

// Image makes a picture of the asked size: /img/<w>x<h>/<name>.<png|jpg|gif|webp>.
// Each name gets its own colour.
func Image(p string) ([]byte, string, bool) {
	parts := strings.Split(strings.TrimPrefix(p, "/img/"), "/")
	if len(parts) != 2 {
		return nil, "", false
	}
	wh := strings.Split(parts[0], "x")
	if len(wh) != 2 {
		return nil, "", false
	}
	w, e1 := strconv.Atoi(wh[0])
	h, e2 := strconv.Atoi(wh[1])
	if e1 != nil || e2 != nil || w < 1 || h < 1 || w > 4000 || h > 4000 {
		return nil, "", false
	}
	ext := strings.ToLower(path.Ext(parts[1]))
	if ext == ".webp" {
		return beansWebP, "image/webp", true
	}
	sum := 0
	for _, c := range parts[1] {
		sum = sum*31 + int(c)
	}
	col := color.RGBA{uint8(60 + sum%150), uint8(90 + (sum/7)%120), uint8(110 + (sum/13)%100), 255}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := col
			if (x/20+y/20)%2 == 0 {
				c.R, c.G = c.R/2+60, c.G/2+60
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	switch ext {
	case ".jpg", ".jpeg":
		_ = jpeg.Encode(&b, img, &jpeg.Options{Quality: 80})
		return b.Bytes(), "image/jpeg", true
	case ".gif":
		_ = gif.Encode(&b, img, nil)
		return b.Bytes(), "image/gif", true
	default:
		_ = png.Encode(&b, img)
		return b.Bytes(), "image/png", true
	}
}

// Serve answers /article, /js-page, /img/..., the small site under /site/
// and /site-visits (false for anything else).
func Serve(w http.ResponseWriter, r *http.Request) bool {
	if serveSite(w, r) {
		return true
	}
	if serveTelegram(w, r) {
		return true
	}
	switch {
	case r.URL.Path == "/news":
		newsMu.Lock()
		v := newsVersion
		newsMu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, newsPage(v))
		return true
	case r.URL.Path == "/news-set": // the tests change the page: /news-set?v=2
		n, _ := strconv.Atoi(r.URL.Query().Get("v"))
		newsMu.Lock()
		newsVersion = n
		newsMu.Unlock()
		return true
	case r.URL.Path == "/zip/Tea-Pack.zip": // a small .zip (for "Unpack by itself")
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for _, f := range [][2]string{{"Tea Pack/readme.txt", "Green tea, black tea, oolong."}, {"Tea Pack/recipes/chai.txt", "Milk, tea, spice."}} {
			wr, _ := zw.Create(f[0])
			_, _ = wr.Write([]byte(f[1]))
		}
		_ = zw.Close()
		w.Header().Set("Content-Type", "application/zip")
		http.ServeContent(w, r, "Tea-Pack.zip", startTime, bytes.NewReader(b.Bytes()))
		return true
	case r.URL.Path == "/article":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, Article)
		return true
	case r.URL.Path == "/js-page":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, JSPage)
		return true
	case strings.HasPrefix(r.URL.Path, "/img/"):
		b, ct, ok := Image(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return true
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(b)
		return true
	}
	return false
}

// A page that changes when the tests say so (for "Watch for changes").
var (
	newsMu      sync.Mutex
	newsVersion int
)

func newsPage(v int) string {
	items := "<li>Green tea harvest starts in March.</li><li>The shop opens daily at 9.</li>"
	if v >= 2 {
		items = "<li>Green tea harvest starts in April.</li><li>The shop opens daily at 9.</li><li>New: white tea from Yunnan.</li>"
	}
	return `<!doctype html><html><head><title>Tea news</title></head><body><main><h1>Tea news</h1>
<p>What is new at the tea garden this season, told plainly for everyone who likes a good cup.</p>
<ul>` + items + `</ul><p>Thank you for reading the tea news. Come back soon for more about tea.</p></main></body></html>`
}
