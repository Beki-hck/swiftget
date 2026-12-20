package grab

import (
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// File hosts whose links are pages with a wait and a download button rather
// than the file itself.
var fileHosts = []string{
	"datanodes.to", "fuckingfast.co", "mediafire.com", "1fichier.com", "gofile.io", "pixeldrain.com",
	"krakenfiles.com", "megaup.net", "uploadhaven.com", "sendspace.com", "uptobox.com", "rapidgator.net",
	"nitroflare.com", "katfile.com", "ddownload.com", "qiwi.gg", "buzzheavier.com", "filespayouts.com",
	"usersdrive.com", "hexload.com", "send.cm", "racaty.io", "upload.ee", "workupload.com", "bowfile.com",
}

// ExtraFileHosts are more host names treated as file hosts (the tests use it).
var ExtraFileHosts []string

// IsFileHost says whether a link is a file host's page.
func IsFileHost(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	for _, list := range [][]string{fileHosts, ExtraFileHosts} {
		for _, f := range list {
			if h == f || strings.HasSuffix(h, "."+f) {
				return true
			}
		}
	}
	return false
}

// Names of parts: game.part01.rar, game.r00, game.7z.001, game.zip.002,
// setup-fitgirl-01.bin, fg-02.bin...
var partName = regexp.MustCompile(`(?i)^(.*?)[\s._-]*(?:part[\s._-]?(\d{1,4})\.rar|\.r(\d{2,3})|\.(?:7z|zip|rar|tar)\.(\d{3})|[\s._-](\d{2,3})\.bin)$`)

// partOf splits a file name into the name of its set and its number.
func partOf(name string) (string, int, bool) {
	m := partName.FindStringSubmatch(name)
	if m == nil {
		return "", 0, false
	}
	for _, g := range m[2:] {
		if g != "" {
			n, _ := strconv.Atoi(g)
			return m[1], n, true
		}
	}
	return "", 0, false
}

var fgExtra = regexp.MustCompile(`(?i)^fg-(optional|selective)`)

var junkInName = regexp.MustCompile(`(?i)(fitgirl[\s-]*repacks?([\s.]+site\b)?|dodi[\s-]*repacks?|elamigos|www\.\S+|\s-+\s|^-+|-+$)`)

// SetName turns "Phantom_Blade_Zero_--_fitgirl-repacks.site_--_" into "Phantom Blade Zero".
func SetName(raw string) string {
	s := strings.NewReplacer("_", " ", ".", " ").Replace(raw)
	for i := 0; i < 3; i++ {
		s = junkInName.ReplaceAllString(s, " ")
		s = strings.Trim(squash(s), " -")
	}
	if s == "" {
		s = "Parts"
	}
	return s
}

// markHostsAndSets flags file host links and groups parts that belong together.
func (p *Page) markHostsAndSets() {
	type member struct {
		i, n int
	}
	groups := map[string][]member{}
	var order []string
	for i := range p.Items {
		it := &p.Items[i]
		if IsFileHost(it.URL) {
			it.HostPage = true
			// https://fuckingfast.co/abc#Game.part01.rar: the name is after the #.
			if u, err := url.Parse(it.URL); err == nil && u.Fragment != "" && strings.Contains(u.Fragment, ".") {
				it.Name = u.Fragment
				if k := kindOf("https://x/" + url.PathEscape(u.Fragment)); k != ItemLink {
					it.Kind = k
				}
			}
			// https://datanodes.to/i4x8ay6lkttw: the name is only in the link's text.
			if t := strings.TrimSpace(it.Text); it.Kind == ItemLink && path.Ext(it.Name) == "" && t != "" && !strings.ContainsAny(t, " /\\\t\n") {
				_, _, part := partOf(t)
				if k := kindOf("https://x/" + url.PathEscape(t)); part || k != ItemLink {
					it.Name, it.Kind = t, k
				}
			}
		}
		// game.7z.001, game.r00: files, though ".001" is not a known type.
		if it.Kind == ItemLink {
			if _, _, part := partOf(it.Name); part {
				it.Kind = ItemFile
			}
		}
		if it.Kind == ItemLink || it.Kind == ItemImage {
			continue
		}
		base, n, ok := partOf(it.Name)
		if !ok {
			// FitGirl also lists extras next to the parts: fg-optional-*.bin, fg-selective-*.bin.
			continue
		}
		key := strings.ToLower(base) + "|" + hostOf(it.URL)
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], member{i, n})
	}
	p.Sets = nil
	for _, key := range order {
		ms := groups[key]
		if len(ms) < 2 {
			continue
		}
		sort.SliceStable(ms, func(a, b int) bool { return ms[a].n < ms[b].n })
		base, _, _ := partOf(p.Items[ms[0].i].Name)
		s := Set{Name: SetName(base), Host: hostOf(p.Items[ms[0].i].URL), HostPage: p.Items[ms[0].i].HostPage}
		for _, m := range ms {
			s.Items = append(s.Items, m.i)
			p.Items[m.i].Set = s.Name
		}
		// Extras of the same release on the same host (optional languages, bonus).
		for i := range p.Items {
			it := &p.Items[i]
			if it.Set == "" && it.Kind != ItemLink && it.Kind != ItemImage && hostOf(it.URL) == s.Host &&
				fgExtra.MatchString(it.Name) {
				it.Set = s.Name
				s.Items = append(s.Items, i)
			}
		}
		p.Sets = append(p.Sets, s)
	}
	if p.Sets == nil {
		p.Sets = []Set{}
	}
	// Same release on other hosts: backups for each other.
	for a := range p.Sets {
		p.Sets[a].Backups = []string{}
		baseA, _, _ := partOf(p.Items[p.Sets[a].Items[0]].Name)
		for b := range p.Sets {
			if a == b || !p.Sets[b].HostPage || !p.Sets[a].HostPage {
				continue
			}
			if baseB, _, _ := partOf(p.Items[p.Sets[b].Items[0]].Name); strings.EqualFold(baseA, baseB) {
				p.Sets[a].Backups = append(p.Sets[a].Backups, p.Sets[b].Host)
			}
		}
	}
}
