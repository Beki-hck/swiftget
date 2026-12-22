package engine

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
)

// Sites that need a username and password (a private server, an FTP site).
// The logins are kept in logins.json in the app data folder, the passwords
// locked with Windows' own encryption, so the file is useless on another PC or
// Windows account. They are not in settings.json and not in backups.

// Login is one site's username and password. Host "example.com" also covers
// "files.example.com"; the longest match wins.
type Login struct {
	Host string `json:"host"`
	User string `json:"user"`
	Pass string `json:"pass,omitempty"` // only in memory and on the way in; never sent to the window
	// Keep: (from the window) keep the saved password, Pass is empty.
	Keep bool `json:"keep,omitempty"`
	// HasPass: (to the window) a password is saved.
	HasPass bool `json:"hasPass,omitempty"`
}

type savedLogin struct {
	Host   string `json:"host"`
	User   string `json:"user"`
	Secret []byte `json:"secret"` // the password, locked
}

func (m *Manager) loginsPath() string { return filepath.Join(m.opt.DataDir, "logins.json") }

func (m *Manager) loadLogins() {
	var saved []savedLogin
	m.readKept(m.loginsPath(), "saved logins", func(b []byte) error {
		var t []savedLogin
		err := json.Unmarshal(b, &t)
		if err == nil {
			saved = t
		}
		return err
	})
	m.logins = nil
	for _, s := range saved {
		p, err := unprotect(s.Secret)
		if err != nil {
			continue // locked on another PC or account
		}
		m.logins = append(m.logins, Login{Host: s.Host, User: s.User, Pass: string(p)})
	}
}

func (m *Manager) saveLoginsLocked() error {
	saved := []savedLogin{}
	for _, l := range m.logins {
		sec, err := protect([]byte(l.Pass))
		if err != nil {
			return errors.New("Could not lock the password: " + err.Error())
		}
		saved = append(saved, savedLogin{Host: l.Host, User: l.User, Secret: sec})
	}
	b, _ := json.MarshalIndent(saved, "", " ")
	return writeKept(m.loginsPath(), b)
}

// Logins lists the saved logins for the window (no passwords).
func (m *Manager) Logins() []Login {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Login{}
	for _, l := range m.logins {
		out = append(out, Login{Host: l.Host, User: l.User, HasPass: l.Pass != ""})
	}
	return out
}

func cleanLoginHost(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if u, err := url.Parse(h); err == nil && u.Host != "" {
		h = u.Hostname()
	}
	h = strings.TrimPrefix(strings.Trim(h, "/. "), "www.")
	if i := strings.IndexAny(h, "/:"); i >= 0 {
		h = h[:i]
	}
	return h
}

// SetLogins replaces the saved logins. A row with Keep and no Pass keeps its
// saved password.
func (m *Manager) SetLogins(list []Login) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old := map[string]string{}
	for _, l := range m.logins {
		old[l.Host+"\x00"+l.User] = l.Pass
	}
	var out []Login
	seen := map[string]bool{}
	for _, l := range list {
		h := cleanLoginHost(l.Host)
		user := strings.TrimSpace(l.User)
		if h == "" && user == "" && l.Pass == "" {
			continue
		}
		if h == "" || !strings.Contains(h, ".") && h != "localhost" {
			return errors.New("Write the site of each login, like files.example.com.")
		}
		if user == "" {
			return errors.New("Write the username for " + h + ".")
		}
		if strings.ContainsAny(user+l.Pass, "\r\n") {
			return errors.New("A username or password cannot have more than one line.")
		}
		pass := l.Pass
		if pass == "" && l.Keep {
			pass = old[h+"\x00"+user]
		}
		if seen[h] {
			return errors.New("There are two logins for " + h + ". Keep one.")
		}
		seen[h] = true
		out = append(out, Login{Host: h, User: user, Pass: pass})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	m.logins = out
	return m.saveLoginsLocked()
}

// rememberLogin keeps the username and password written in a link
// (ftp://user:pass@host/...), so the link itself can be kept without it.
func (m *Manager) rememberLogin(host, user, pass string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	host = cleanLoginHost(host)
	for i := range m.logins {
		if m.logins[i].Host == host {
			m.logins[i].User, m.logins[i].Pass = user, pass
			_ = m.saveLoginsLocked()
			return
		}
	}
	m.logins = append(m.logins, Login{Host: host, User: user, Pass: pass})
	_ = m.saveLoginsLocked()
}

// loginFor finds the saved login of a host (nil = none).
func (m *Manager) loginFor(host string) *url.Userinfo {
	host = strings.TrimPrefix(strings.ToLower(host), "www.")
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Login
	for i := range m.logins {
		l := &m.logins[i]
		if host == l.Host || strings.HasSuffix(host, "."+l.Host) {
			if best == nil || len(l.Host) > len(best.Host) {
				best = l
			}
		}
	}
	if best == nil {
		return nil
	}
	return url.UserPassword(best.User, best.Pass)
}

// loginTransport adds a saved login to requests for its own site (and only
// there: each request, also after a redirect, is matched by its own host), and
// sends ftp:// links to the FTP reader.
type loginTransport struct {
	base  http.RoundTripper
	login func(host string) *url.Userinfo
}

func (t loginTransport) RoundTrip(orig *http.Request) (*http.Response, error) {
	resp, err := t.roundTrip(orig)
	if resp != nil {
		resp.Request = orig // the saved login never shows up in the link SwiftGet keeps
	}
	return resp, err
}

func (t loginTransport) roundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.User == nil && req.Header.Get("Authorization") == "" {
		if u := t.login(req.URL.Hostname()); u != nil {
			req = req.Clone(req.Context())
			if req.URL.Scheme == "ftp" {
				req.URL.User = u
			} else {
				p, _ := u.Password()
				req.SetBasicAuth(u.Username(), p)
			}
		}
	}
	if req.URL.Scheme == "ftp" {
		return ftpRoundTrip(req)
	}
	return t.base.RoundTrip(req)
}

// withLogins wraps the client so saved logins and ftp:// links work.
func (m *Manager) withLogins(c *http.Client) *http.Client {
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c2 := *c
	c2.Transport = loginTransport{base: base, login: m.loginFor}
	return &c2
}

// WebLink says whether a link is one SwiftGet downloads (http, https, ftp).
func WebLink(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "ftp") && u.Host != ""
}

// Protect locks a secret with Windows' own encryption for this user (other
// packages keep secrets this way too, like the Telegram bot's key).
func Protect(b []byte) ([]byte, error) { return protect(b) }

// Unprotect opens a secret locked by Protect.
func Unprotect(b []byte) ([]byte, error) { return unprotect(b) }
