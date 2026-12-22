package engine

// What happens to downloads goes into SwiftGet's log (<data>\swiftget.log,
// set up by main), so a "problem report" can tell why a download stopped.
// Nothing private goes in: links keep only their site and path (no query,
// no #part, no user:password), and cookies, passwords and Referer never.

import (
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Logf writes one line to SwiftGet's log with every link in it made safe.
func Logf(format string, args ...any) {
	log.Print(Scrub(fmt.Sprintf(format, args...)))
}

var linkRe = regexp.MustCompile(`(?i)\b(?:https?|ftp|wss?)://[^\s"'<>()]+|\bmagnet:\?[^\s"'<>]+`)

// Scrub makes every link in s safe for the log.
func Scrub(s string) string {
	return linkRe.ReplaceAllStringFunc(s, SafeLink)
}

// SafeLink keeps a link's site and path only: "https://site/dir/file.zip".
// A magnet becomes "magnet:(name)"; a path is cut to 120 letters.
func SafeLink(raw string) string {
	if strings.HasPrefix(strings.ToLower(raw), "magnet:") {
		if u, err := url.Parse(raw); err == nil {
			if dn := u.Query().Get("dn"); dn != "" {
				return "magnet:(" + clipLog(dn, 80) + ")"
			}
		}
		return "magnet:(…)"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(link)"
	}
	p := u.EscapedPath()
	if dec, err := url.PathUnescape(p); err == nil {
		p = dec
	}
	return u.Scheme + "://" + u.Hostname() + portOf(u) + clipLog(p, 120)
}

func portOf(u *url.URL) string {
	if u.Port() == "" {
		return ""
	}
	return ":" + u.Port()
}

func clipLog(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// kindOf names what sort of download d is, for the log.
func kindOf(d *Download) string {
	switch {
	case d.Torrent != nil:
		return "torrent"
	case d.Video != nil:
		return "video"
	case strings.HasPrefix(strings.ToLower(d.URL), "ftp:"):
		return "ftp"
	}
	return "file"
}

func sizeLog(n int64) string {
	switch {
	case n <= 0:
		return "size unknown"
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+1023)>>10)
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.2f GB", float64(n)/(1<<30))
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	return time.Since(t).Round(time.Second).String()
}

// logEnd writes how a run ended. Called with Manager.mu held, after the
// status is set.
func (j *job) logEnd(err error) {
	d := j.d
	took := ago(j.began)
	switch {
	case j.reason == stopRemove:
		Logf("removed #%s %q", d.ID, d.FileName)
	case d.Status == StatusDone:
		Logf("done #%s %q, %s in %s, %d retries, virus check: %s", d.ID, d.FileName, sizeLog(d.Size), took, d.Retries, d.Scan)
	case j.reason == stopClose:
		Logf("#%s stopped because SwiftGet is closing (carries on next time)", d.ID)
	case j.reason == stopPause:
		Logf("paused #%s after %s", d.ID, took)
	case j.reason == stopSchedule:
		Logf("#%s waits (outside the download hours, or a full-screen game is running)", d.ID)
	case d.Status == StatusLink:
		Logf("#%s link ran out: getting a fresh one from the file host's page (%v)", d.ID, err)
	case d.Status == StatusError:
		Logf("FAILED #%s %q after %s: %s [cause: %v]", d.ID, d.FileName, took, d.Error, err)
	default:
		Logf("#%s ended as %s after %s (%v)", d.ID, d.Status, took, err)
	}
}
