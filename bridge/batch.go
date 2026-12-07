package bridge

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"swiftget/engine"
)

// Batch lists: one line like https://site/photos/img[001-200].jpg stands for
// 200 links (img001.jpg ... img200.jpg). Letters work too: part[a-f].zip.
// Several brackets in one line make every mix of them.

// MaxBatch is the most links one paste may make.
const MaxBatch = 5000

var batchRe = regexp.MustCompile(`\[(\d+)-(\d+)\]|\[([a-zA-Z])-([a-zA-Z])\]`)

// expandLine turns one line into its links (the line itself when it has no range).
func expandLine(line string) ([]string, error) {
	loc := batchRe.FindStringSubmatchIndex(line)
	if loc == nil {
		return []string{line}, nil
	}
	m := batchRe.FindStringSubmatch(line)
	var items []string
	if m[1] != "" {
		a, err1 := strconv.Atoi(m[1])
		b, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil {
			return nil, errors.New("A number range is too big: " + m[0])
		}
		width := 0
		if len(m[1]) > 1 && m[1][0] == '0' { // 001 keeps three digits
			width = len(m[1])
		}
		step := 1
		if b < a {
			step = -1
		}
		if abs(b-a)+1 > MaxBatch {
			return nil, fmt.Errorf("%s makes more than %d links. Use a smaller range.", m[0], MaxBatch)
		}
		for i := a; ; i += step {
			items = append(items, fmt.Sprintf("%0*d", width, i))
			if i == b {
				break
			}
		}
	} else {
		a, b := m[3][0], m[4][0]
		if (a >= 'a') != (b >= 'a') {
			return nil, errors.New("Use small letters on both sides, or capitals on both: " + m[0])
		}
		step := 1
		if b < a {
			step = -1
		}
		for c := int(a); ; c += step {
			items = append(items, string(rune(c)))
			if c == int(b) {
				break
			}
		}
	}
	head, tail := line[:loc[0]], line[loc[1]:]
	var out []string
	for _, it := range items {
		rest, err := expandLine(tail)
		if err != nil {
			return nil, err
		}
		for _, r := range rest {
			out = append(out, head+it+r)
			if len(out) > MaxBatch {
				return nil, fmt.Errorf("This makes more than %d links. Use smaller ranges.", MaxBatch)
			}
		}
	}
	return out, nil
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ExpandLinks splits pasted text into links (one per line), expanding ranges.
// Empty lines and lines starting with # are skipped; repeats are kept once.
func ExpandLinks(text string) ([]string, error) {
	ls, err := ExpandGrouped(text)
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.URL
	}
	return out, err
}

// Linked is one link of a list, with the group it goes in: the links a
// range makes (photo[001-200].jpg) are one group, named after the pattern.
type Linked struct {
	URL   string
	Group string
}

// ExpandGrouped is ExpandLinks, also telling each link's group.
func ExpandGrouped(text string) ([]Linked, error) {
	var out []Linked
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		links, err := expandLine(line)
		if err != nil {
			return nil, err
		}
		group := ""
		if len(links) > 1 {
			group = line
			if u, err := url.Parse(line); err == nil && path.Base(u.Path) != "" && path.Base(u.Path) != "/" {
				group = path.Base(u.Path)
			}
		}
		for _, l := range links {
			if !seen[l] {
				seen[l] = true
				out = append(out, Linked{URL: l, Group: group})
			}
		}
		if len(out) > MaxBatch {
			return nil, fmt.Errorf("This makes more than %d links. Add them in smaller groups.", MaxBatch)
		}
	}
	return out, nil
}

// BatchInfo is the preview the Add box shows under a pasted range.
type BatchInfo struct {
	Count int    `json:"count"` // links in all
	Batch bool   `json:"batch"` // some line had a range
	First string `json:"first"`
	Last  string `json:"last"`
	Error string `json:"error"`
}

// BatchPreview says how many links the pasted text makes.
func (a *App) BatchPreview(text string) BatchInfo {
	links, err := ExpandLinks(text)
	if err != nil {
		return BatchInfo{Error: err.Error(), Batch: true}
	}
	b := BatchInfo{Count: len(links), Batch: batchRe.MatchString(text)}
	if len(links) > 0 {
		b.First, b.Last = links[0], links[len(links)-1]
	}
	return b
}

// ExpandBatch gives the links a pasted text makes (for the window, which
// sends video and torrent links to their own boxes).
func (a *App) ExpandBatch(text string) ([]string, error) { return ExpandLinks(text) }

// Duplicate is a link that is already in the list.
type Duplicate struct {
	Link   string `json:"link"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

// Duplicates lists which of the links are already in the list (same link).
func (a *App) Duplicates(links []string) []Duplicate {
	have := map[string]engine.View{}
	for _, d := range a.m.Snapshot().Downloads {
		have[d.URL] = d
	}
	var out []Duplicate
	for _, l := range links {
		if d, ok := have[strings.TrimSpace(l)]; ok {
			out = append(out, Duplicate{Link: l, ID: d.ID, Name: d.FileName, Status: string(d.Status)})
		}
	}
	return out
}
