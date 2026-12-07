package grab

import (
	"context"
	"net/http"
	"strings"
)

// BrowserAgent is how SwiftGet introduces itself when it reads a page by
// itself: as a normal browser, because some sites send robots a different page.
const BrowserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"

// MaxPage is the largest page SwiftGet reads (bigger pages are cut off).
const MaxPage = 15 << 20

// Fetch reads the page at pageURL and finds what is on it (no hidden browser).
func Fetch(ctx context.Context, c *http.Client, pageURL string) (*Page, error) {
	return (&Reader{Client: c}).Read(ctx, pageURL)
}

func plainNetError(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "no such host"):
		return "this site name was not found. Check the link."
	case strings.Contains(s, "timeout") || strings.Contains(s, "deadline"):
		return "the site took too long to answer."
	case strings.Contains(s, "refused"):
		return "the site refused the connection."
	case strings.Contains(s, "certificate"):
		return "the site's security certificate is not valid."
	}
	return s
}
