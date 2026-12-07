package testpage

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// A small website under /site/ for "Follow links" and "Offline copy":
//
//	/site/              Tea Handbook (start)  -> green, black, js, logout, /other/page, outside site
//	/site/green         Green tea  (a table, a PDF) -> deep/matcha
//	/site/black         Black tea  (a picture)      -> deep/assam
//	/site/js            Oolong tea, built by a script (a plain read sees nothing)
//	/site/deep/matcha   Matcha -> deep/deeper
//	/site/deep/assam    Assam
//	/site/deep/deeper   Deeper
//	/site/logout        must never be visited by SwiftGet
//	/site/style.css     imports fonts.css, background picture
//	/other/page         outside /site/
var sitePages = map[string]string{
	"/site/": page("Tea Handbook", `<h1>Tea Handbook</h1>
<p>Welcome to the tea handbook. It explains the main kinds of tea, how they are grown and how to brew them well at home.</p>
<img src="/img/200x100/tea-field.png" alt="A tea field">
<ul><li><a href="/site/green">Green tea</a></li><li><a href="/site/black">Black tea</a></li><li><a href="/site/js">Oolong tea</a></li></ul>
<p>See also <a href="/other/page">another part of the site</a> and <a href="https://elsewhere.example/tea">a page on another site</a>.</p>
<p style="background:url(/img/16x16/dot.png)">Questions? <a href="/site/logout">Log out</a></p>`),
	"/site/green": page("Green tea", `<h1>Green tea</h1>
<p>Green tea is picked, steamed or pan fired, rolled and dried. It is not left to oxidise, so it keeps its colour.</p>
<table><caption>Brewing</caption><tr><th>Tea</th><th>Water</th><th>Minutes</th></tr><tr><td>Sencha</td><td>75 C</td><td>2</td></tr><tr><td>Gunpowder</td><td>80 C</td><td>3</td></tr></table>
<img src="/img/100x50/matcha-s.jpg" srcset="/img/100x50/matcha-s.jpg 100w, /img/200x100/matcha-m.jpg 200w, /img/400x200/matcha-l.jpg 400w" sizes="50vw" alt="A bowl of matcha">
<p>Read <a href="/site/deep/matcha">about matcha</a> or get the <a href="/file/8192/green-guide.pdf">green tea guide</a>. Back to <a href="/site/">the start</a>.</p>`),
	"/site/black": page("Black tea", `<h1>Black tea</h1>
<p>Black tea is fully oxidised before it is dried, which gives it a dark colour and a strong taste that holds up to milk.</p>
<figure><img src="/img/300x150/black-leaves.jpg" alt="Black tea leaves"><figcaption>Black tea leaves.</figcaption></figure>
<p>One famous black tea is <a href="/site/deep/assam#history">Assam</a>.</p>`),
	"/site/deep/matcha": page("Matcha", `<h1>Matcha</h1><p>Matcha is green tea ground into a fine powder and whisked with hot water rather than steeped.</p>
<p><a href="/site/deep/deeper">Even deeper</a></p>`),
	"/site/deep/assam":  page("Assam", `<h1 id="history">Assam</h1><p>Assam tea comes from the lowlands of north east India, where it grows in a hot and wet climate.</p>`),
	"/site/deep/deeper": page("Deeper", `<h1>Deeper</h1><p>This page is three links away from the start of the handbook, so only a deep follow finds it.</p>`),
	"/other/page":       page("Elsewhere", `<h1>Elsewhere</h1><p>This page is on the same site but outside the handbook part of it.</p>`),
}

func page(title, body string) string {
	return `<!doctype html><html><head><meta charset="utf-8"><title>` + title + ` | Tea</title>
<link rel="stylesheet" href="/site/style.css" integrity="sha384-x" crossorigin="anonymous"><link rel="icon" href="/img/32x32/favicon.png">
<script src="/site/app.js"></script></head><body>
<nav><a href="/site/">Home</a> <a href="/site/green">Green</a></nav>
<main>` + body + `</main><footer>Tea Handbook</footer></body></html>`
}

// The script-built page: its text only exists after the script runs.
const siteJS = `<!doctype html><html><head><meta charset="utf-8"><title>Oolong | Tea</title>
<link rel="stylesheet" href="/site/style.css">
<script>document.addEventListener('DOMContentLoaded', function () {
  document.getElementById('app').innerHTML = '<h1>Oolong tea</h1><p>Oolong is partly oxidised, somewhere between green and black tea. ' +
    'This text was written by a script, so only a real browser sees it.</p>';
});</script><script>var a = 1;</script><script>var b = 2;</script></head>
<body><div id="app">Loading…</div></body></html>`

const siteCSS = `@import "fonts.css";
body { background: #f7f3ea url('/img/10x10/paper.png'); font-family: Georgia, serif; }
h1 { color: #2d5a27; }`

const siteFonts = `.note { background-image: url("../img/12x12/leaf.png"); }`

// gallery: 40 pictures that each take 0.4 s, so saving an offline copy
// takes a few seconds (for the progress and Stop tests). Not linked from
// the handbook.
func gallery() string {
	var b strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&b, `<figure><img src="/slowimg/img/320x200/photo-%02d.jpg" alt="Photo %d"></figure>`, i, i)
	}
	return page("Gallery", `<h1>Gallery</h1><p>Forty photos of tea gardens, terraces, pickers and drying racks, from many countries and seasons.</p>`+b.String())
}

var (
	visitMu sync.Mutex
	visits  = map[string]int{}
)

func visit(p string) {
	visitMu.Lock()
	visits[p]++
	visitMu.Unlock()
}

// Visits returns how often each /site/ and /other/ path was asked for.
func Visits() map[string]int {
	visitMu.Lock()
	defer visitMu.Unlock()
	out := map[string]int{}
	for k, v := range visits {
		out[k] = v
	}
	return out
}

// ResetVisits forgets the visits.
func ResetVisits() {
	visitMu.Lock()
	visits = map[string]int{}
	visitMu.Unlock()
}

func serveSite(w http.ResponseWriter, r *http.Request) bool {
	if serveFileHost(w, r) || serveVideo(w, r) || serveTorrent(w, r) || serveSearch(w, r) {
		return true
	}
	p := r.URL.Path
	if p == "/site-visits" {
		v := Visits()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
		return true
	}
	if strings.HasPrefix(p, "/slowimg/") {
		select {
		case <-time.After(400 * time.Millisecond):
		case <-r.Context().Done():
			return true
		}
		b, ct, ok := Image(strings.TrimPrefix(p, "/slowimg"))
		if !ok {
			http.NotFound(w, r)
			return true
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(b)
		return true
	}
	if !strings.HasPrefix(p, "/site") && !strings.HasPrefix(p, "/other/") {
		return false
	}
	visit(p)
	html := func(s string) { w.Header().Set("Content-Type", "text/html; charset=utf-8"); fmt.Fprint(w, s) }
	switch p {
	case "/site":
		http.Redirect(w, r, "/site/", http.StatusMovedPermanently)
	case "/site/js":
		html(siteJS)
	case "/site/gallery":
		html(gallery())
	case "/site/logout":
		html("<p>You are logged out.</p>")
	case "/site/style.css":
		w.Header().Set("Content-Type", "text/css")
		fmt.Fprint(w, siteCSS)
	case "/site/fonts.css":
		w.Header().Set("Content-Type", "text/css")
		fmt.Fprint(w, siteFonts)
	case "/site/app.js":
		w.Header().Set("Content-Type", "text/javascript")
		fmt.Fprint(w, "console.log('tea');")
	default:
		s, ok := sitePages[p]
		if !ok {
			http.NotFound(w, r)
			return true
		}
		html(s)
	}
	return true
}
