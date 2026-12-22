// Package catcher is the small door through which the SwiftGet browser
// extension hands over downloads. It listens only on this computer
// (127.0.0.1) and only answers SwiftGet's own extension: web pages cannot use
// it, because a browser always tells the truth about where a request comes
// from (the "Origin"), and a page can never claim to be an extension.
//
//	POST /hello   -> {"app":"SwiftGet","version":"..."}   (is SwiftGet running?)
//	POST /add     body {"url","referrer","cookie","userAgent","fileName"} -> {"id":"..."}
//	POST /grab    body {"url","title","html","cookie","userAgent","mode"} -> {"id":"..."}   (Save this page / Download all game parts)
//	POST /video/look  body VideoAsk -> what the video holds (qualities) + a token   (SwiftGet button on a video)
//	POST /video/add   body {"token","quality"} -> {"id":"..."}
//	POST /video/box   body {"token"} -> {}   (opens the full video box in SwiftGet's window)
//	POST /torrent body {"link","cookie"} -> {}   (a magnet link clicked, or a .torrent file: opens the torrent box)
//	GET  /live    a WebSocket: the live line for going through file host pages (see Live)
package catcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"swiftget/engine"
)

// ExtensionID is fixed by the "key" in extension/manifest.json, so it is the
// same on every computer, whatever folder the extension is loaded from.
const ExtensionID = "fcjiocjnfcpjningeabidaiokhbeilch"

// Ports are tried in order. Windows sometimes reserves blocks of ports (on
// this PC 8775-8874 and others), so there are spares; the extension tries the
// same list. Keep both lists the same (extension/background.js).
var Ports = []int{7810, 17810, 27810}

// Page is a web page as the browser shows it (for "Save this page"
// and "Download all game parts").
type Page struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	HTML      string `json:"html"`
	Cookie    string `json:"cookie"`
	UserAgent string `json:"userAgent"`
	Mode      string `json:"mode"` // "parts" = only the game parts on it
}

// VideoAsk: the SwiftGet button on a video in Chrome was clicked. Nothing is
// ever sent before that click.
type VideoAsk struct {
	Page      string          `json:"page"`    // the page (or the player's frame inside a page)
	Top       string          `json:"top"`     // the page in the address bar
	Title     string          `json:"title"`   // the page's title
	Src       string          `json:"src"`     // the <video>'s own link, when it is a real one
	Streams   []string        `json:"streams"` // video links this tab played (.m3u8, .mpd, video files), newest last
	Cookies   json.RawMessage `json:"cookies"` // the sign-in for the page's site (chrome.cookies list)
	Cookie    string          `json:"cookie"`  // the same as a Cookie header for the page
	UserAgent string          `json:"userAgent"`
}

// VideoButton is what the SwiftGet button on a video needs from the app.
type VideoButton struct {
	Look func(VideoAsk) (any, error)
	Add  func(token, quality string) (string, error)
	Box  func(token string) error
	Open func(page string) error // "On this page" in the popup: the video box for a video page
}

// TorrentAsk: a magnet link was clicked in Chrome, or Chrome was about to
// download a .torrent file (Link is then its web link, Cookie the sign-in
// for that site).
type TorrentAsk struct {
	Link   string `json:"link"`
	Cookie string `json:"cookie"`
}

// MaxPage is the biggest page the extension may send.
const MaxPage = 25 << 20

// Server answers the extension.
type Server struct {
	Add      func(engine.AddOptions) (string, error)
	Grab     func(Page) (string, error) // optional: "Save this page"
	OnCaught func(id string)            // optional: show the window, select the download
	Live     *Live                      // optional: the live line (GET /live)
	Video    *VideoButton               // optional: the SwiftGet button on videos
	Torrent  func(TorrentAsk) error     // optional: magnet links and .torrent files
	Show     func()                     // optional: "Open SwiftGet" in the popup
	Version  string
	// Origin allowed to talk to us. Empty = the real extension.
	Origin string
}

func (s *Server) origin() string {
	if s.Origin != "" {
		return s.Origin
	}
	return "chrome-extension://" + ExtensionID
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// localHost reports whether the Host header names this computer. This stops
// "DNS rebinding", where a web site makes its own name point at 127.0.0.1.
func localHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	return h == "127.0.0.1" || strings.EqualFold(h, "localhost")
}

// Handler returns the web handler.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localHost(r.Host) {
			reply(w, http.StatusForbidden, map[string]string{"error": "wrong host"})
			return
		}
		if r.Header.Get("Origin") != s.origin() {
			reply(w, http.StatusForbidden, map[string]string{"error": "only the SwiftGet extension may use this"})
			return
		}
		if r.URL.Path == "/live" && r.Method == http.MethodGet && s.Live != nil {
			s.Live.serve(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", s.origin())
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "POST")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodPost {
			reply(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
			return
		}
		switch r.URL.Path {
		case "/hello":
			reply(w, http.StatusOK, map[string]string{"app": "SwiftGet", "version": s.Version})
		case "/add":
			var o engine.AddOptions
			if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&o); err != nil {
				reply(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
				return
			}
			id, err := s.Add(o)
			if err != nil {
				engine.Logf("browser sent %s, not added: %v", o.URL, err)
				reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			engine.Logf("browser sent #%s: %s", id, o.URL)
			if s.OnCaught != nil {
				s.OnCaught(id)
			}
			reply(w, http.StatusOK, map[string]string{"id": id})
		case "/grab":
			if s.Grab == nil {
				reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
				return
			}
			var p Page
			if err := json.NewDecoder(io.LimitReader(r.Body, MaxPage)).Decode(&p); err != nil {
				reply(w, http.StatusBadRequest, map[string]string{"error": "bad request (or the page is too big)"})
				return
			}
			id, err := s.Grab(p)
			if err != nil {
				reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			reply(w, http.StatusOK, map[string]string{"id": id})
		case "/torrent":
			var t TorrentAsk
			if s.Torrent == nil {
				reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
				return
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&t); err != nil || t.Link == "" {
				reply(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
				return
			}
			if err := s.Torrent(t); err != nil {
				reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			reply(w, http.StatusOK, map[string]string{})
		case "/show":
			if s.Show == nil {
				reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
				return
			}
			s.Show()
			reply(w, http.StatusOK, map[string]string{})
		case "/video/open":
			var q struct {
				Page string `json:"page"`
			}
			if s.Video == nil || s.Video.Open == nil {
				reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
				return
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&q); err != nil || q.Page == "" {
				reply(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
				return
			}
			if err := s.Video.Open(q.Page); err != nil {
				reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			reply(w, http.StatusOK, map[string]string{})
		case "/video/look", "/video/add", "/video/box":
			s.video(w, r)
		default:
			reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
		}
	})
}

func (s *Server) video(w http.ResponseWriter, r *http.Request) {
	if s.Video == nil {
		reply(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	fail := func(err error) { reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()}) }
	body := io.LimitReader(r.Body, 2<<20)
	if r.URL.Path == "/video/look" {
		var a VideoAsk
		if err := json.NewDecoder(body).Decode(&a); err != nil {
			fail(errors.New("bad request"))
			return
		}
		v, err := s.Video.Look(a)
		if err != nil {
			fail(err)
			return
		}
		reply(w, http.StatusOK, v)
		return
	}
	var q struct {
		Token   string `json:"token"`
		Quality string `json:"quality"`
	}
	if err := json.NewDecoder(body).Decode(&q); err != nil || q.Token == "" {
		fail(errors.New("bad request"))
		return
	}
	if r.URL.Path == "/video/box" {
		if err := s.Video.Box(q.Token); err != nil {
			fail(err)
			return
		}
		reply(w, http.StatusOK, map[string]string{})
		return
	}
	id, err := s.Video.Add(q.Token, q.Quality)
	if err != nil {
		fail(err)
		return
	}
	reply(w, http.StatusOK, map[string]string{"id": id})
}

// Listen starts answering on the first free port of ports. It returns the
// port used, or an error if every port is taken.
func Listen(h http.Handler, ports []int) (*http.Server, int, error) {
	var errs []string
	for _, p := range ports {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
		go func() { _ = srv.Serve(ln) }()
		return srv, p, nil
	}
	return nil, 0, errors.New("no free port for the browser extension: " + strings.Join(errs, "; "))
}
