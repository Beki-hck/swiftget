package engine

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Checking links before downloading: is each one there, how big, what name.

// LinkCheck is what was found about one link.
type LinkCheck struct {
	URL   string `json:"url"`
	OK    bool   `json:"ok"`
	Name  string `json:"name"`
	Size  int64  `json:"size"` // -1 = unknown
	Why   string `json:"why"`  // when not OK, in plain words
	Parts bool   `json:"parts"`
}

// CheckLinks asks each web link's server about its file, 8 at a time (at
// most 500 links). File hosts' pages and other web pages are reported as such.
func (m *Manager) CheckLinks(links []string) []LinkCheck {
	if len(links) > 500 {
		links = links[:500]
	}
	out := make([]LinkCheck, len(links))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, l := range links {
		wg.Add(1)
		go func(i int, l string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = m.checkOne(strings.TrimSpace(l))
		}(i, l)
	}
	wg.Wait()
	return out
}

func (m *Manager) checkOne(l string) LinkCheck {
	c := LinkCheck{URL: l, Size: -1}
	u, err := url.Parse(l)
	if err != nil || !WebLink(u) {
		c.Why = "Not a download link."
		return c
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info, err := probe(ctx, m.client, l, extraHeaders{})
	if err != nil {
		c.Why = friendly(err)
		return c
	}
	if info.HTML {
		c.Why = "This is a web page, not a file (a file host's page or a page with a download button)."
		return c
	}
	c.OK, c.Size, c.Parts = true, info.Size, info.Resumable
	c.Name = info.FileName
	if c.Name == "" {
		c.Name = fileNameFrom("", info.FinalURL, "")
	}
	return c
}
