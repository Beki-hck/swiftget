package catcher

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Live is a lasting line to the extension (GET /live, a WebSocket), so
// SwiftGet can ask it to go through file host pages in Chrome: open the page
// in a background tab, wait out the countdown, press the buttons, and hand
// back the real file link. Only one extension is connected at a time (the
// newest). The app sends a "ping" every 20 s, which also keeps the
// extension's background part awake (Chrome 116+).
type Live struct {
	OnMessage func(Msg)            // a message from the extension
	OnChange  func(connected bool) // optional

	mu   sync.Mutex
	conn *websocket.Conn
	wmu  sync.Mutex
}

// Msg is one message on the live line, either way:
//
//	app -> extension: ping; resolve {job, page, name}; cancel {job};
//	  reload {version} (a newer extension is in its folder: take it)
//	extension -> app: hello {version}; pong; note {job, text};
//	  needYou {job, text} (a check only a person can do; the tab was brought forward);
//	  link {job, url, referrer, cookie, userAgent, fileName};
//	  cookies {job, text} (answer to app's cookies {job, url}: the browser's
//	  YouTube cookies as JSON, after YouTube's "not a robot" check);
//	  failed {job, text, again, wait}
type Msg struct {
	Type      string `json:"type"`
	Job       string `json:"job,omitempty"`
	Page      string `json:"page,omitempty"`
	Name      string `json:"name,omitempty"`
	Text      string `json:"text,omitempty"`
	Again     bool   `json:"again,omitempty"`
	Wait      int    `json:"wait,omitempty"` // seconds to wait before trying again
	URL       string `json:"url,omitempty"`
	Referrer  string `json:"referrer,omitempty"`
	Cookie    string `json:"cookie,omitempty"`
	UserAgent string `json:"userAgent,omitempty"`
	FileName  string `json:"fileName,omitempty"`
	Version   string `json:"version,omitempty"`
}

// Connected says whether an extension is on the line.
func (l *Live) Connected() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.conn != nil
}

// ErrNoExtension: nothing is connected.
var ErrNoExtension = errors.New("Chrome with the SwiftGet extension is not connected")

// Send sends a message to the extension.
func (l *Live) Send(m Msg) error {
	l.mu.Lock()
	c := l.conn
	l.mu.Unlock()
	if c == nil {
		return ErrNoExtension
	}
	b, _ := json.Marshal(m)
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.WriteMessage(websocket.TextMessage, b)
}

func (l *Live) set(c *websocket.Conn) (old *websocket.Conn) {
	l.mu.Lock()
	old, l.conn = l.conn, c
	l.mu.Unlock()
	return old
}

// serve is called by the door after it checked the Host and the Origin.
func (l *Live) serve(w http.ResponseWriter, r *http.Request) {
	up := websocket.Upgrader{
		CheckOrigin:     func(*http.Request) bool { return true }, // checked by the door already
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
	}
	c, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(256 << 10) // a YouTube sign-in can be tens of KB
	if old := l.set(c); old != nil {
		_ = old.Close()
	}
	log.Print("browser extension connected")
	if l.OnChange != nil {
		l.OnChange(true)
	}
	done := make(chan struct{})
	go func() { // keep it awake, and notice a line that went quiet
		t := time.NewTicker(20 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if l.Send(Msg{Type: "ping"}) != nil {
					return
				}
			}
		}
	}()
	defer func() {
		close(done)
		_ = c.Close()
		l.mu.Lock()
		mine := l.conn == c
		if mine {
			l.conn = nil
		}
		l.mu.Unlock()
		if mine && l.OnChange != nil {
			l.OnChange(false)
		}
	}()
	for {
		_ = c.SetReadDeadline(time.Now().Add(75 * time.Second))
		_, b, err := c.ReadMessage()
		if err != nil {
			log.Printf("browser extension line closed: %v", err)
			return
		}
		var m Msg
		if json.Unmarshal(b, &m) != nil || m.Type == "" || m.Type == "pong" {
			continue
		}
		if l.OnMessage != nil {
			l.OnMessage(m)
		}
	}
}
