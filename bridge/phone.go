package bridge

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// Send to phone: a finished file is offered on the home network for a while
// (30 minutes). The window shows a QR code; the phone's camera opens the link
// and the phone downloads the file. Only someone with the secret link (on the
// same Wi-Fi) can get it, and only that file.

// ShareTime is how long a phone link works.
var ShareTime = 30 * time.Minute

type share struct {
	path    string
	name    string
	expires time.Time
}

// phoneListen opens the door for the phone (a test keeps it on this computer,
// so Windows Firewall does not ask about the test program).
var phoneListen = net.Listen

type phoneServer struct {
	host   string // the address shown in links (Wi-Fi first)
	hosts  string // every address it listens on, joined (to see when they change)
	port   int
	ln     net.Listener   // on host
	lns    []net.Listener // on every home address (only those: never 0.0.0.0)
	mu     sync.Mutex
	shares map[string]share // secret -> file
	remote string           // secret of the phone remote ("" = off)
	app    *App
}

var (
	phoneMu sync.Mutex
	phones  = map[*App]*phoneServer{}
	// PhoneAddr lets the tests choose the address (default: this PC's home-network address).
	PhoneAddr func() (string, error)
	phoneNow  = time.Now
	// PhonePorts are tried in turn for the phone's door (0 = any free one).
	PhonePorts = []int{7830, 17830, 27830, 0}
)

// homeIP is one address of this computer on a network.
type homeIP struct {
	Iface string // Windows' name for the connection ("Wi-Fi", "Ethernet", ...)
	IP    string
}

// virtualIface says whether a connection is a made-up one (Hyper-V, WSL, VPN,
// VirtualBox...) that a phone can never reach.
func virtualIface(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"vethernet", "vpn", "virtual", "vmware", "hyper-v", "wsl", "loopback", "tailscale", "zerotier", "hamachi", "bluetooth"} {
		if strings.Contains(n, w) {
			return true
		}
	}
	return false
}

func wifiIface(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "wi-fi") || strings.Contains(n, "wifi") || strings.Contains(n, "wireless") || strings.Contains(n, "wlan")
}

// orderHome keeps the home-network addresses and puts Wi-Fi ones first:
// phones are on Wi-Fi, and some routers never pass anything
// between their cable sockets and their Wi-Fi. "out" (the way Windows goes
// to the internet) comes next.
// Connections Windows treats as Public (public) are left out; publicOnly
// says that was the only reason nothing is left.
func orderHome(all []homeIP, out string, public map[string]bool) (list []string, publicOnly bool) {
	var wifi, rest []string
	seen := map[string]bool{}
	for _, h := range all {
		ip := net.ParseIP(h.IP)
		if ip == nil || ip.To4() == nil || !ip.IsPrivate() || virtualIface(h.Iface) || seen[h.IP] {
			continue
		}
		if public[h.Iface] {
			publicOnly = true
			continue
		}
		seen[h.IP] = true
		if wifiIface(h.Iface) {
			wifi = append(wifi, h.IP)
		} else if h.IP == out {
			rest = append([]string{h.IP}, rest...)
		} else {
			rest = append(rest, h.IP)
		}
	}
	list = append(wifi, rest...)
	return list, publicOnly && len(list) == 0
}

// homeAddrs finds this computer's addresses on the home network (Wi-Fi first).
func homeAddrs() ([]string, error) {
	out := ""
	// No data is sent: this only asks Windows which way it would go out.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		out = c.LocalAddr().(*net.UDPAddr).IP.String()
		c.Close()
	}
	var all []homeIP
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				all = append(all, homeIP{i.Name, n.IP.String()})
			}
		}
	}
	// If Windows cannot say which networks are Public, none are left out
	// (the link is still secret; this only adds a check on top).
	public, _ := publicIfaces()
	l, publicOnly := orderHome(all, out, public)
	if len(l) > 0 {
		return l, nil
	}
	if publicOnly {
		return nil, errPublicOnly
	}
	return nil, errors.New("This computer is not on a home network (Wi-Fi or cable), so the phone cannot reach it.")
}

func (a *App) phone() (*phoneServer, string, error) {
	phoneMu.Lock()
	p := phones[a]
	if p == nil {
		p = &phoneServer{shares: map[string]share{}, app: a}
		phones[a] = p
	}
	phoneMu.Unlock()
	var hosts []string
	if PhoneAddr != nil {
		h, err := PhoneAddr()
		if err != nil {
			return nil, "", err
		}
		hosts = []string{h}
	} else {
		var err error
		if hosts, err = homeAddrs(); err != nil {
			// No home network any more (moved to a Public one, or none):
			// stop listening on the old addresses.
			p.mu.Lock()
			for _, l := range p.lns {
				_ = l.Close()
			}
			p.ln, p.lns, p.hosts = nil, nil, ""
			p.mu.Unlock()
			return nil, "", err
		}
	}
	host, joined := hosts[0], strings.Join(hosts, ",")
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln == nil || p.hosts != joined { // first time, or the computer's addresses changed
		for _, l := range p.lns {
			_ = l.Close()
		}
		p.ln, p.lns = nil, nil
		// Only on the home network addresses (Windows may ask once: allow it).
		// The same port each time, so a phone's bookmark keeps working (another one if taken).
		var ln net.Listener
		var err error
		for _, port := range PhonePorts {
			if ln, err = phoneListen("tcp4", net.JoinHostPort(host, strconv.Itoa(port))); err == nil {
				break
			}
		}
		if err != nil {
			return nil, "", errors.New("SwiftGet could not open its door for the phone: " + err.Error())
		}
		port := ln.Addr().(*net.TCPAddr).Port
		p.ln, p.lns, p.host, p.hosts, p.port = ln, []net.Listener{ln}, host, joined, port
		for _, h := range hosts[1:] { // the other connections, same port (skipped if taken)
			if l, err := phoneListen("tcp4", net.JoinHostPort(h, strconv.Itoa(port))); err == nil {
				p.lns = append(p.lns, l)
			}
		}
		for _, l := range p.lns {
			srv := &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 10 * time.Second}
			go func(l net.Listener) { _ = srv.Serve(l) }(l)
		}
	}
	return p, host, nil
}

func (p *phoneServer) serve(w http.ResponseWriter, r *http.Request) {
	// /p/<secret>/<name>, or the remote: /r/<secret>/...
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 3)
	if len(parts) >= 2 && parts[0] == "r" {
		p.serveRemote(w, r, parts)
		return
	}
	if len(parts) < 2 || parts[0] != "p" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	p.mu.Lock()
	s, ok := p.shares[parts[1]]
	if ok && phoneNow().After(s.expires) {
		delete(p.shares, parts[1])
		ok = false
	}
	p.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `<!doctype html><meta name="viewport" content="width=device-width"><body style="font:18px sans-serif;padding:24px">This link has run out. In SwiftGet on the computer, click "Send to phone" again.</body>`)
		return
	}
	sendFile(w, r, s.path, s.name)
}

// sendFile sends a file to the phone as a download (it can resume).
func sendFile(w http.ResponseWriter, r *http.Request, path, name string) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "The file is not on the computer any more.", http.StatusGone)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.Error(w, "The file is not on the computer any more.", http.StatusGone)
		return
	}
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(name))
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// PhoneShare is what the "Send to phone" box shows.
type PhoneShare struct {
	URL     string `json:"url"`
	QR      string `json:"qr"` // a PNG picture as a data: link
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Minutes int    `json:"minutes"`
}

// SendToPhone offers a finished download to phones on the home network.
func (a *App) SendToPhone(id string) (PhoneShare, error) {
	path, size, err := a.awayFile(id)
	if err != nil {
		return PhoneShare{}, err
	}
	p, host, err := a.phone()
	if err != nil {
		return PhoneShare{}, err
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	secret := hex.EncodeToString(b)
	name := filepath.Base(path)
	p.mu.Lock()
	now := phoneNow()
	for k, s := range p.shares { // tidy old ones
		if now.After(s.expires) {
			delete(p.shares, k)
		}
	}
	life := a.shareTime()
	p.shares[secret] = share{path: path, name: name, expires: now.Add(life)}
	p.mu.Unlock()
	link := fmt.Sprintf("http://%s:%d/p/%s/%s", host, p.port, secret, urlName(name))
	png, err := qrcode.Encode(link, qrcode.Medium, 320)
	if err != nil {
		return PhoneShare{}, errors.New("SwiftGet could not make the QR code: " + err.Error())
	}
	return PhoneShare{URL: link, QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), Name: name, Size: size,
		Minutes: int(life / time.Minute)}, nil
}

// StopPhone ends every phone link at once (the box's "Stop sharing").
func (a *App) StopPhone() {
	phoneMu.Lock()
	p := phones[a]
	phoneMu.Unlock()
	if p == nil {
		return
	}
	p.mu.Lock()
	p.shares = map[string]share{}
	p.mu.Unlock()
}

// shareTime is how long a new phone link works (Settings > Phone).
func (a *App) shareTime() time.Duration {
	if n := a.m.Settings().PhoneMinutes; n > 0 {
		return time.Duration(n) * time.Minute
	}
	return ShareTime
}

// SharedNow is one file being offered to phones now.
type SharedNow struct {
	Name    string `json:"name"`
	Minutes int    `json:"minutes"` // left
}

// PhoneShares lists the files phones can get now (Settings > Phone).
func (a *App) PhoneShares() []SharedNow {
	out := []SharedNow{}
	phoneMu.Lock()
	p := phones[a]
	phoneMu.Unlock()
	if p == nil {
		return out
	}
	now := phoneNow()
	p.mu.Lock()
	for _, s := range p.shares {
		if left := s.expires.Sub(now); left > 0 {
			out = append(out, SharedNow{Name: s.name, Minutes: int((left + time.Minute - 1) / time.Minute)})
		}
	}
	p.mu.Unlock()
	return out
}

// SetSpeedMode: the Full / Browse / Slow buttons under the speed.
func (a *App) SetSpeedMode(mode string) error { return a.m.SetSpeedMode(mode) }
