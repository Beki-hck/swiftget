// Package grab reads a web page and finds what can be taken from it: the main
// text (as an ordered list of headings, paragraphs, lists, tables and
// pictures, without menus, ads and footers), the pictures, videos, documents,
// other files and links, and the tables. It then saves a choice of them
// neatly: the text as a Word / PDF / Markdown document with its pictures in
// place, the tables as Excel / CSV, the files into sorted folders, and a list
// of where everything came from.
package grab

import "strings"

// Run is a piece of text inside a paragraph, with its look.
type Run struct {
	Text   string `json:"t"`
	Href   string `json:"href,omitempty"` // a link
	Bold   bool   `json:"b,omitempty"`
	Italic bool   `json:"i,omitempty"`
	Code   bool   `json:"c,omitempty"`
}

// Block kinds, in the order they appear on the page.
const (
	KindHeading = "heading" // Level 1-6
	KindPara    = "para"
	KindItem    = "item"  // a list item: Level = depth (1 = top), Ordered, List = which list
	KindQuote   = "quote" // a paragraph inside a quotation
	KindCode    = "code"  // preformatted text (Text keeps its spaces and lines)
	KindImage   = "image" // Src (full size when the page links to it), Alt, Caption
	KindTable   = "table" // Table = index in Page.Tables
	KindRule    = "rule"  // a dividing line
)

// Block is one part of the main text.
type Block struct {
	Kind    string `json:"kind"`
	Level   int    `json:"level,omitempty"`
	Ordered bool   `json:"ordered,omitempty"`
	List    int    `json:"list,omitempty"`
	Runs    []Run  `json:"runs,omitempty"`
	Text    string `json:"text,omitempty"`
	Src     string `json:"src,omitempty"`
	Alt     string `json:"alt,omitempty"`
	Caption string `json:"caption,omitempty"`
	Table   int    `json:"table"`
}

// PlainText is the block's text without looks.
func (b Block) PlainText() string {
	if b.Kind == KindCode {
		return b.Text
	}
	s := ""
	for _, r := range b.Runs {
		s += r.Text
	}
	return s
}

// Item kinds.
const (
	ItemImage    = "image"
	ItemVideo    = "video" // videos and sound
	ItemDocument = "document"
	ItemFile     = "file" // programs, archives and other files
	ItemLink     = "link" // a link to another page
)

// Item is something on the page that can be downloaded (or, for links, listed).
type Item struct {
	URL       string `json:"url"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`            // file name from the link
	Text      string `json:"text,omitempty"`  // link text or picture description
	Thumb     string `json:"thumb,omitempty"` // small picture shown on the page, when URL is the full-size one
	Host      string `json:"host"`
	Same      bool   `json:"same"`      // on the same site as the page
	InContent bool   `json:"inContent"` // part of the main text (not menus or sidebars)
	Small     bool   `json:"small"`     // probably an icon, logo or tracking pixel
	// HostPage: the link is a file host's page (a wait and a button, then the
	// file), gone through in Chrome by the extension.
	HostPage bool   `json:"hostPage"`
	Set      string `json:"set,omitempty"` // the group of parts it belongs to (e.g. a game)
}

// Set is a group of files that belong together, like the 57 parts of a
// game: they are saved together in one folder.
type Set struct {
	Name     string `json:"name"`
	Items    []int  `json:"items"` // indexes in Page.Items, in part order
	Host     string `json:"host"`
	HostPage bool   `json:"hostPage"` // the parts are on a file host's pages
	// Backups: other file hosts on the page with the same parts; a part this
	// host has lost is taken from them in turn.
	Backups []string `json:"backups"`
}

// MirrorsOf finds the same file (by name) on other file hosts' pages of the
// page, for item i ("" names never match).
func (p *Page) MirrorsOf(i int) []string {
	name := strings.ToLower(strings.TrimSpace(p.Items[i].Name))
	if name == "" || !p.Items[i].HostPage {
		return nil
	}
	host := hostOf(p.Items[i].URL)
	var out []string
	seen := map[string]bool{host: true}
	for j, it := range p.Items {
		h := hostOf(it.URL)
		if j == i || !it.HostPage || seen[h] || strings.ToLower(strings.TrimSpace(it.Name)) != name {
			continue
		}
		seen[h] = true
		out = append(out, it.URL)
	}
	return out
}

// Table is a table of data from the page.
type Table struct {
	Caption string     `json:"caption,omitempty"`
	Rows    [][]string `json:"rows"`
	Header  bool       `json:"header"` // the first row is a heading row
}

// Page is everything found on one web page.
type Page struct {
	URL    string  `json:"url"`
	Title  string  `json:"title"`
	Host   string  `json:"host"`
	Blocks []Block `json:"blocks"`
	Items  []Item  `json:"items"`
	Tables []Table `json:"tables"`
	Words  int     `json:"words"`
	// Thin: the page has little text but many scripts, so it probably builds
	// itself in the browser and parts may be missing from a plain read.
	Thin bool `json:"thin"`
	// Rendered: read with a hidden Chrome (the page's scripts ran first).
	Rendered bool `json:"rendered"`
	// Pages read (more than one after "Follow links").
	Pages []PageRef `json:"pages"`
	// Problems: pages that could not be read, in plain words.
	Problems []string `json:"problems"`
	// Sets: groups of parts found among the files.
	Sets []Set `json:"sets"`
	// Sources: the HTML of each page as read, for the offline copy.
	Sources []Source `json:"-"`
}

// PageRef is one page that was read.
type PageRef struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Words    int    `json:"words"`
	Rendered bool   `json:"rendered"`
}

// Source is a page's HTML as it was read.
type Source struct {
	URL   string
	Title string
	HTML  []byte
}
