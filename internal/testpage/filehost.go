package testpage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var startTime = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// A fake paste page and a fake file host, like FitGirl's paste pages and
// DataNodes:
//
//	/paste/            a "PrivateBin" page: the links are only written by its script
//	/host/<id>/<name>  step 1: "Continue unlocks in 2 s", then a Continue button (it also opens an ad pop-up)
//	/host/<id>/<name>?step=2   step 2: 2 s, then (for ids starting with "c") a "quick check" to tick, then "Download"
//	/host/f<id>/<name> a page like FuckingFast's (7 Dec): its DOWNLOAD button has no link address,
//	                   the first click opens ads, the second asks the site (POST /hostgo/...), which
//	                   answers with an HX-Redirect header to the file
//	/host/u<id>/<name> a page whose button SwiftGet cannot know ("Grab the file" on a plain box):
//	                   the person shows it once, then it is remembered (/paste/?teach=1 uses only these)
//	/hostfile/<token>/<name>   the file (the token runs out when /host-expire is called)
//	/hostsha/<name>    the SHA-256 the file should have
//	/ad                an ad page (pop-ups open it)
//
// The paste lists 4 parts of "Tea Quest", fg-selective-english.bin and
// fg-selective-french.bin and fg-optional-bonus.bin. The host name of the
// links is "localhost" (the page itself is opened on 127.0.0.1), so the app
// can be told that "localhost" is a file host.

// HostFileSize is the size of a fake host file.
func HostFileSize(name string) int {
	n := 0
	for _, c := range name {
		n = n*31 + int(c)
	}
	if n < 0 {
		n = -n
	}
	return 200<<10 + n%(100<<10)
}

var (
	hostMu     sync.Mutex
	hostTokens = map[string]string{} // token -> name
	hostData   = map[string][]byte{}
)

// HostFile is the content of a fake host file (always the same for a name).
func HostFile(name string) []byte {
	hostMu.Lock()
	defer hostMu.Unlock()
	if b, ok := hostData[name]; ok {
		return b
	}
	b := make([]byte, HostFileSize(name))
	seed := int64(0)
	for _, c := range name {
		seed = seed*131 + int64(c)
	}
	rand.New(rand.NewSource(seed)).Read(b)
	hostData[name] = b
	return b
}

// PasteParts are the files the fake paste lists.
var PasteParts = []string{
	"Tea_Quest_--_fitgirl-repacks.site_--_.part1.rar", "Tea_Quest_--_fitgirl-repacks.site_--_.part2.rar",
	"Tea_Quest_--_fitgirl-repacks.site_--_.part3.rar", "Tea_Quest_--_fitgirl-repacks.site_--_.part4.rar",
	"fg-selective-english.bin", "fg-selective-french.bin", "fg-optional-bonus.bin",
}

const pastePage = `<!doctype html><html><head><meta charset="utf-8"><title>Official Pastebin</title>
<script>var privatebin = { version: '1.6.2' };</script>
<script>
document.addEventListener('DOMContentLoaded', function () {
  // The paste is "unlocked" in the browser with the key after the # in the link.
  if (!location.hash) { document.getElementById('prettyprint').textContent = 'Could not decrypt data (missing key)'; return; }
  var names = %s, ids = %s, out = '';
  for (var i = 0; i < names.length; i++) {
    var u = location.protocol + '//localhost:' + location.port + '/host/' + ids[i] + '/' + names[i];
    out += '<a href="' + u + '">' + u + '</a>\n';
  }
  document.getElementById('prettyprint').innerHTML = 'Download links\n' + out;
});
</script><script>var x = 1;</script></head><body>
<main><p>Click the image below for original site</p><pre id="prettyprint">Loading…</pre></main>
<footer><p>Official Pastebin is a minimalist, open source online pastebin where the server has zero knowledge of
pasted data. Data is encrypted and decrypted in the browser using 256 bits AES. More information on the project page.
This text is here so the page does not look empty to a plain read, like the real one: it has enough words that a
simple word count would not notice the links are missing, which is why such pages are always opened in a browser.</p></footer>
</body></html>`

func pasteIDs(check, teach bool) []string {
	var ids []string
	for i := range PasteParts {
		id := fmt.Sprintf("p%02d", i+1)
		if teach {
			ids = append(ids, fmt.Sprintf("u%02d", i+1))
			continue
		}
		if check && i == 1 {
			id = "c" + id[1:] // the second part asks for the quick check
		}
		if i == 3 {
			id = "f" + id[1:] // the fourth part is on a page like FuckingFast's
		}
		ids = append(ids, id)
	}
	return ids
}

func quoteList(l []string) string {
	q := make([]string, len(l))
	for i, s := range l {
		q[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(q, ",") + "]"
}

const hostStep1 = `<!doctype html><html><head><meta charset="utf-8"><title>Download %[1]s</title></head><body>
<header><a href="/premium">Premium</a> <a href="/app">Desktop app</a> <button>Sign in</button></header>
<main><h1>%[1]s</h1>
<section><h2>Free download</h2><p id="wait">Continue unlocks in 2 s</p>
<form method="get" action=""><input type="hidden" name="step" value="2"><button id="go" type="submit" disabled>Continue</button></form></section>
<section><h2>Premium</h2><a href="/premium" class="btn">Download now with Premium</a></section></main>
<script>
var left = 2; var t = setInterval(function () { left--; document.getElementById('wait').textContent = 'Continue unlocks in ' + left + ' s';
  if (left <= 0) { clearInterval(t); document.getElementById('go').disabled = false; } }, 1000);
document.getElementById('go').addEventListener('click', function () {
  window.open('/ad', '_blank');
  var a = document.createElement('a'); a.href = '/ad?via=link'; a.target = '_blank'; document.body.appendChild(a); a.click(); // ads that do not use window.open
});
</script></body></html>`

const hostStep2 = `<!doctype html><html><head><meta charset="utf-8"><title>Download %[1]s</title></head><body>
<main><h1>%[1]s</h1><p id="wait">Your link is being made: 2 s</p>
<div id="check" hidden class="cf-turnstile"><label><input type="checkbox" id="human"> I am a person</label>
<input type="hidden" name="cf-turnstile-response" value=""></div>
<a id="dl" href="%[2]s" hidden>Download</a></main>
<script>
var needCheck = %[3]t;
function ready() { if (needCheck) { document.getElementById('check').hidden = false; } else { document.getElementById('dl').hidden = false; } }
setTimeout(ready, 2000);
document.getElementById('human').addEventListener('change', function () {
  document.querySelector('[name=cf-turnstile-response]').value = 'ok-' + Date.now();
  document.getElementById('check').hidden = true; document.getElementById('dl').hidden = false; });
</script></body></html>`

// Like FuckingFast: the button is <a hx-post=...> with no href (htmx), so a
// helper that only looks at a[href] never sees it.
const hostFF = `<!doctype html><html><head><meta charset="utf-8"><title>%[1]s</title></head><body>
<header><a href="/">Index</a> <a href="/premium">Login</a></header>
<main><h1>%[1]s</h1>
<a class="link-button text-5xl" hx-post="%[2]s" hx-swap="none" rel="noopener">DOWNLOAD</a>
<p>Size: 0.3MB | Downloads: 68453</p>
<p>First click - open ads. Second - start download</p>
<p>ACHTUNG! All downloads happen in this window. If some ad shows you a "Download" button, close that page and return back here.</p>
<p>If you think this file violates content policy, <a href="/premium">report here</a></p></main>
<script>
var clicks = 0;
document.querySelector('.link-button').addEventListener('click', function () {
  clicks++;
  if (clicks === 1) { window.open('/ad', '_blank'); return; }
  fetch(this.getAttribute('hx-post'), { method: 'POST', headers: { 'HX-Request': 'true' } }).then(function (r) {
    var to = r.headers.get('HX-Redirect'); if (to) location.href = to; });
});
</script></body></html>`

// A button no rule knows: a plain box with words no host uses.
const hostOdd = `<!doctype html><html><head><meta charset="utf-8"><title>%[1]s</title>
<style>.get-file-box{display:inline-block;padding:14px 28px;background:#246;color:#fff;cursor:pointer}</style></head><body>
<main><h1>%[1]s</h1><div class="get-file-box" tabindex="0">Grab the file ⤓</div></main>
<script>document.querySelector('.get-file-box').addEventListener('click', function () { location.href = %[2]q; });</script>
</body></html>`

var hostGo = regexp.MustCompile(`^/hostgo/([a-z0-9]+)/([^/]+)$`)

var hostPath = regexp.MustCompile(`^/host/([a-z0-9]+)/([^/]+)$`)

func newToken(name string) string {
	hostMu.Lock()
	defer hostMu.Unlock()
	t := fmt.Sprintf("t%d", len(hostTokens)+1)
	hostTokens[t] = name
	return t
}

// ExpireHostLinks makes every link given so far stop working.
func ExpireHostLinks() {
	hostMu.Lock()
	hostTokens = map[string]string{}
	hostMu.Unlock()
}

func serveFileHost(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	html := func(s string) { w.Header().Set("Content-Type", "text/html; charset=utf-8"); fmt.Fprint(w, s) }
	switch {
	case p == "/paste/":
		html(fmt.Sprintf(pastePage, quoteList(PasteParts), quoteList(pasteIDs(r.URL.Query().Get("check") == "1", r.URL.Query().Get("teach") == "1"))))
	case p == "/premium" || p == "/app":
		visit(p) // the tests check these are never opened
		html("<html><body><h1>Pay to download faster</h1></body></html>")
	case p == "/ad":
		visit("/ad")
		html("<html><body><h1>Win a prize!</h1></body></html>")
	case p == "/host-expire":
		ExpireHostLinks()
		fmt.Fprint(w, "ok")
	case strings.HasPrefix(p, "/hostsha/"):
		h := sha256.Sum256(HostFile(strings.TrimPrefix(p, "/hostsha/")))
		fmt.Fprint(w, hex.EncodeToString(h[:]))
	case strings.HasPrefix(p, "/hostfile/"):
		parts := strings.SplitN(strings.TrimPrefix(p, "/hostfile/"), "/", 2)
		hostMu.Lock()
		name, ok := hostTokens[parts[0]]
		hostMu.Unlock()
		if len(parts) != 2 || !ok {
			w.WriteHeader(403)
			fmt.Fprint(w, "This link has expired.")
			return true
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		http.ServeContent(w, r, "", startTime, strings.NewReader(string(HostFile(name))))
	case hostGo.MatchString(p):
		m := hostGo.FindStringSubmatch(p)
		if r.Method != http.MethodPost || r.Header.Get("HX-Request") != "true" {
			w.WriteHeader(405)
			return true
		}
		visit("/hostgo/" + m[1])
		w.Header().Set("HX-Redirect", "/hostfile/"+newToken(m[2])+"/"+m[2])
		fmt.Fprint(w, "OK")
	default:
		m := hostPath.FindStringSubmatch(p)
		if m == nil {
			return false
		}
		visit("/host/" + m[1])
		if strings.HasPrefix(m[1], "u") {
			html(fmt.Sprintf(hostOdd, m[2], "/hostfile/"+newToken(m[2])+"/"+m[2]))
			return true
		}
		if strings.HasPrefix(m[1], "f") {
			html(fmt.Sprintf(hostFF, m[2], "/hostgo/"+m[1]+"/"+m[2]))
			return true
		}
		if r.URL.Query().Get("step") != "2" {
			html(fmt.Sprintf(hostStep1, m[2]))
			return true
		}
		link := "/hostfile/" + newToken(m[2]) + "/" + m[2]
		html(fmt.Sprintf(hostStep2, m[2], link, strings.HasPrefix(m[1], "c")))
	}
	return true
}
