package video

import (
	"fmt"
	"os"
	"strings"

	"swiftget/engine"
)

// Access is what a site needs to show a video to you: your sign-in (cookies
// from Chrome, in the "cookies.txt" layout yt-dlp reads) and the page you
// watched it on. It comes from the SwiftGet button in Chrome.
type Access struct {
	Cookies   string // cookies.txt text ("" = none); never saved to disk except for the moment yt-dlp runs
	Referer   string
	UserAgent string
}

// AccessOf is the Access a video download carries.
func AccessOf(v engine.Video) Access {
	return Access{Cookies: v.Cookies, Referer: v.Referer, UserAgent: v.UserAgent}
}

// Cookie is one cookie as Chrome gives it (chrome.cookies.getAll).
type Cookie struct {
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Secure   bool    `json:"secure"`
	HostOnly bool    `json:"hostOnly"`
	Expires  float64 `json:"expirationDate"` // 0 = until Chrome closes
	Name     string  `json:"name"`
	Value    string  `json:"value"`
}

// CookiesText writes cookies in the cookies.txt layout.
func CookiesText(cs []Cookie) string {
	if len(cs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n")
	seen := map[string]bool{}
	for _, c := range cs {
		dom := strings.TrimSpace(c.Domain)
		if dom == "" || c.Name == "" || strings.ContainsAny(dom+c.Path+c.Name+c.Value, "\t\r\n") {
			continue
		}
		sub := "TRUE"
		if c.HostOnly {
			dom = strings.TrimPrefix(dom, ".")
			sub = "FALSE"
		} else if !strings.HasPrefix(dom, ".") {
			dom = "." + dom
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		key := dom + "\t" + path + "\t" + c.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		sec := "FALSE"
		if c.Secure {
			sec = "TRUE"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", dom, sub, path, sec, int64(c.Expires), c.Name, c.Value)
	}
	return b.String()
}

// args are yt-dlp's options for this access. done removes the cookie file
// (call it when yt-dlp has finished).
func (a Access) args() (args []string, done func(), err error) {
	done = func() {}
	if a.Referer != "" && !strings.ContainsAny(a.Referer, "\r\n") {
		args = append(args, "--referer", a.Referer)
	}
	if a.UserAgent != "" && !strings.ContainsAny(a.UserAgent, "\r\n") {
		args = append(args, "--user-agent", a.UserAgent)
	}
	if strings.TrimSpace(a.Cookies) != "" {
		f, err := os.CreateTemp("", "swiftget-signin-*.txt")
		if err != nil {
			return nil, done, err
		}
		_, werr := f.WriteString(a.Cookies)
		cerr := f.Close()
		if werr != nil || cerr != nil {
			_ = os.Remove(f.Name())
			return nil, done, fmt.Errorf("could not pass on the sign-in: %v %v", werr, cerr)
		}
		name := f.Name()
		args = append(args, "--cookies", name)
		done = func() { _ = os.Remove(name) }
	}
	return args, done, nil
}
