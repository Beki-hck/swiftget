package grab

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"swiftget/internal/testpage"
)

func site(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/latin1":
			w.Header().Set("Content-Type", "text/html; charset=windows-1252")
			_, _ = w.Write([]byte("<html><body><h1>Caf\xe9 menu</h1><p>Cr\xe8me br\xfbl\xe9e and caf\xe9 au lait, served all day long in our small caf\xe9.</p></body></html>"))
		case r.URL.Path == "/a-file.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.4"))
		case r.URL.Path == "/broken-pic":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><body><article><h1>Pictures</h1><p>`+strings.Repeat("Some words about pictures. ", 20)+`</p>
<img src="/img/200x100/fine.png" alt="fine"><img src="/missing.png" alt="A lost picture"></article></body></html>`)
		case testpage.Serve(w, r):
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func texts(p *Page, kind string) []string {
	var out []string
	for _, b := range p.Blocks {
		if b.Kind == kind {
			out = append(out, b.PlainText())
		}
	}
	return out
}

func item(p *Page, suffix string) *Item {
	for i := range p.Items {
		if strings.HasSuffix(p.Items[i].URL, suffix) {
			return &p.Items[i]
		}
	}
	return nil
}

func TestReadsTheArticleInOrderWithoutTheClutter(t *testing.T) {
	p, err := Parse("http://farm.test/guide/coffee", strings.NewReader(testpage.Article))
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Coffee Growing Guide" || p.Host != "farm.test" || p.Thin {
		t.Fatalf("title %q host %q thin %v", p.Title, p.Host, p.Thin)
	}
	// Order of the main text.
	var order []string
	for _, b := range p.Blocks {
		order = append(order, b.Kind+":"+b.PlainText())
	}
	all := strings.Join(order, "\n")
	want := []string{"heading:Coffee Growing Guide", "para:Ethiopia is the birthplace", "image:", "heading:What you need",
		"item:Good soil", "item:Banana", "heading:Steps", "item:Plant the seeds.", "quote:Coffee is a gift", "heading:Yield by region",
		"table:", "code:Mon  water\nThu  water", "image:", "para:Download the full guide"}
	pos := 0
	for _, w := range want {
		i := strings.Index(all[pos:], w)
		if i < 0 {
			t.Fatalf("%q missing or out of order in:\n%s", w, all)
		}
		pos += i + len(w)
	}
	// No clutter.
	for _, junk := range []string{"cookies", "About us", "Partner shop", "Popular", "All rights reserved", "Share this", "Accept"} {
		if strings.Contains(all, junk) {
			t.Errorf("clutter %q in the main text", junk)
		}
	}
	// Lists: depth, numbering, and each list on its own.
	for _, b := range p.Blocks {
		switch b.PlainText() {
		case "Banana":
			if b.Level != 2 || b.Ordered {
				t.Errorf("Banana: level %d ordered %v", b.Level, b.Ordered)
			}
		case "Plant the seeds.":
			if b.Level != 1 || !b.Ordered {
				t.Errorf("numbered list item: level %d ordered %v", b.Level, b.Ordered)
			}
		case "Water every two days.":
			if len(b.Runs) != 3 || !b.Runs[1].Italic || b.Runs[1].Text != "two" {
				t.Errorf("looks inside a line were lost: %+v", b.Runs)
			}
		}
	}
	// Links inside text keep their address.
	var linked bool
	for _, b := range p.Blocks {
		for _, r := range b.Runs {
			if r.Text == "a list of varieties" && r.Href == "http://farm.test/varieties" {
				linked = true
			}
		}
	}
	if !linked {
		t.Error("the link inside the paragraph lost its address")
	}
	// Pictures: the big one behind the small one; caption kept.
	var img *Block
	for i := range p.Blocks {
		if p.Blocks[i].Kind == KindImage {
			img = &p.Blocks[i]
			break
		}
	}
	if img == nil || img.Src != "http://farm.test/img/1600x1000/farm-full.jpg" || img.Caption != "A coffee farm in Sidama." || img.Alt != "Coffee farm in Sidama" {
		t.Fatalf("first picture = %+v", img)
	}

	// Items.
	cases := []struct {
		suffix, kind    string
		same, in, small bool
	}{
		{"/img/1600x1000/farm-full.jpg", ItemImage, true, true, false},
		{"/img/300x200/beans.webp", ItemImage, true, true, false},
		{"/img/120x40/site-logo.png", ItemImage, true, false, true},
		{"/img/1x1/pixel.gif", ItemImage, true, false, true},
		{"/img/300x250/ad-banner.jpg", ItemImage, true, false, false},
		{"/coffee-guide.pdf", ItemDocument, true, true, false},
		{"/planting-calendar.xlsx", ItemDocument, true, true, false},
		{"/harvest.mp4", ItemVideo, true, true, false},
		{"/photos.zip", ItemFile, true, true, false},
		{"partner.example.org/shop", ItemLink, false, false, false},
		{"/varieties", ItemLink, true, true, false},
	}
	for _, c := range cases {
		it := item(p, c.suffix)
		if it == nil {
			t.Errorf("%s not found", c.suffix)
			continue
		}
		if it.Kind != c.kind || it.Same != c.same || it.InContent != c.in || it.Small != c.small {
			t.Errorf("%s: kind %s same %v in %v small %v, want %s %v %v %v", c.suffix, it.Kind, it.Same, it.InContent, it.Small, c.kind, c.same, c.in, c.small)
		}
	}
	if it := item(p, "/farm-full.jpg"); it.Thumb != "http://farm.test/img/400x250/farm-small.jpg" {
		t.Errorf("thumbnail = %q", it.Thumb)
	}
	if item(p, "/img/400x250/farm-small.jpg") != nil {
		t.Error("the small copy of the picture was listed as well as the big one")
	}
	if it := item(p, "/harvest.mp4"); it.Thumb != "http://farm.test/img/640x360/poster.jpg" {
		t.Errorf("video poster = %q", it.Thumb)
	}
	seen := map[string]bool{}
	for _, it := range p.Items {
		if seen[it.URL] {
			t.Errorf("listed twice: %s", it.URL)
		}
		seen[it.URL] = true
	}

	// Table.
	if len(p.Tables) != 1 {
		t.Fatalf("%d tables", len(p.Tables))
	}
	tb := p.Tables[0]
	if tb.Caption != "Yield by region" || !tb.Header || len(tb.Rows) != 4 || tb.Rows[1][1] != "1,250" || tb.Rows[3][0] != "Harar" {
		t.Fatalf("table = %+v", tb)
	}
}

func TestPageBuiltByScriptIsFlagged(t *testing.T) {
	p, err := Parse("http://x.test/js-page", strings.NewReader(testpage.JSPage))
	if err != nil {
		t.Fatal(err)
	}
	if !p.Thin {
		t.Fatal("a page that builds itself with scripts was not flagged")
	}
}

func TestLayoutTablesAreNotDataTables(t *testing.T) {
	page := `<html><body><table><tr><td><table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table></td><td>menu</td></tr></table>
<table><tr><td>only one cell</td></tr></table></body></html>`
	p, _ := Parse("http://x.test/", strings.NewReader(page))
	if len(p.Tables) != 1 || p.Tables[0].Rows[0][0] != "A" {
		t.Fatalf("tables = %+v, want just the inner data table", p.Tables)
	}
}

func TestFetchReadsTheRightLettersAndExplainsProblems(t *testing.T) {
	srv := site(t)
	p, err := Fetch(context.Background(), nil, srv.URL+"/latin1")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Café menu" || !strings.Contains(texts(p, KindPara)[0], "Crème brûlée") {
		t.Fatalf("letters came out wrong: %q %q", p.Title, texts(p, KindPara))
	}
	for path, want := range map[string]string{"/nothing-here": "not found", "/a-file.pdf": "is a file, not a web page"} {
		if _, err := Fetch(context.Background(), nil, srv.URL+path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", path, err, want)
		}
	}
	if _, err := Fetch(context.Background(), nil, "ftp://x/y"); err == nil {
		t.Error("an ftp link was accepted")
	}
}

// readZip returns the files inside a .docx / .xlsx and checks every XML part
// is well formed (a broken one makes Word or Excel refuse the file).
func readZip(t *testing.T, file string) map[string][]byte {
	t.Helper()
	zr, err := zip.OpenReader(file)
	if err != nil {
		t.Fatalf("%s is not a valid Office file: %v", filepath.Base(file), err)
	}
	defer zr.Close()
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = b
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(b))
			for {
				if _, err := d.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s: %s is broken XML: %v", filepath.Base(file), f.Name, err)
				}
			}
		}
	}
	return out
}

var tagText = regexp.MustCompile(`<w:t[^>]*>([^<]*)</w:t>`)

func TestSaveEverything(t *testing.T) {
	srv := site(t)
	p, err := Fetch(context.Background(), nil, srv.URL+"/article")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	queued := map[string]string{}
	queue := func(it Item, dir string) error {
		mu.Lock()
		defer mu.Unlock()
		queued[it.URL] = dir
		return nil
	}
	var picks []int
	for i, it := range p.Items {
		if (it.InContent && !it.Small) || strings.HasSuffix(it.URL, "/about") {
			picks = append(picks, i)
		}
	}
	formats := []string{"docx", "md"}
	if Browser() != "" {
		formats = append(formats, "pdf")
	}
	dir := filepath.Join(t.TempDir(), "Coffee Growing Guide (farm)")
	r := Save(context.Background(), nil, p, Choice{Folder: dir, Items: picks, Text: true, Formats: formats, Tables: []int{0}, TableFormats: []string{"xlsx", "csv"}}, queue)
	if len(r.Problems) > 0 {
		t.Fatalf("problems: %v", r.Problems)
	}

	// Files went to the download list, sorted into folders.
	wantQ := map[string]string{
		"/img/1600x1000/farm-full.jpg": "Pictures", "/img/300x200/beans.webp": "Pictures", "/coffee-guide.pdf": "Documents",
		"/planting-calendar.xlsx": "Documents", "/harvest.mp4": "Videos", "/photos.zip": "Files",
	}
	if r.Queued != len(wantQ) {
		t.Errorf("queued %d files, want %d: %v", r.Queued, len(wantQ), queued)
	}
	for suffix, folder := range wantQ {
		found := false
		for u, d := range queued {
			if strings.HasSuffix(u, suffix) {
				found = true
				if d != filepath.Join(dir, folder) {
					t.Errorf("%s queued into %s, want %s", suffix, d, folder)
				}
			}
		}
		if !found {
			t.Errorf("%s not queued", suffix)
		}
	}
	for u := range queued {
		if strings.HasSuffix(u, "/varieties") || strings.HasSuffix(u, "/about") {
			t.Errorf("a page link was queued as a download: %s", u)
		}
	}

	// Word: valid, everything in order, both pictures inside (the WebP one turned into PNG).
	z := readZip(t, filepath.Join(dir, "Coffee Growing Guide.docx"))
	doc := string(z["word/document.xml"])
	var words []string
	for _, m := range tagText.FindAllStringSubmatch(doc, -1) {
		words = append(words, m[1])
	}
	text := strings.Join(words, "|")
	pos := 0
	for _, w := range []string{"Coffee Growing Guide", "birthplace", "What you need", "Good soil", "Banana", "Steps", "Plant the seeds.",
		"Coffee is a gift", "Region", "Sidama", "1,250", "Mon  water", "Thu  water", "full guide (PDF)"} {
		i := strings.Index(text[pos:], w)
		if i < 0 {
			t.Fatalf("Word document: %q missing or out of order in %s", w, text)
		}
		pos += i + len(w)
	}
	if n := strings.Count(doc, "<w:drawing>"); n != 2 {
		t.Errorf("Word document has %d pictures, want 2", n)
	}
	var media []string
	for name := range z {
		if strings.HasPrefix(name, "word/media/") {
			media = append(media, name)
		}
	}
	sort.Strings(media)
	if len(media) != 2 || !strings.HasSuffix(media[0], ".jpeg") || !strings.HasSuffix(media[1], ".png") {
		t.Errorf("pictures inside = %v, want one JPEG and one PNG", media)
	}
	if !strings.Contains(doc, `w:pStyle w:val="Heading2"`) || !strings.Contains(doc, "<w:tbl>") || !strings.Contains(doc, "<w:hyperlink") {
		t.Error("headings, table or links missing from the Word document")
	}
	if strings.Contains(doc, "cookies") || strings.Contains(doc, "Partner shop") {
		t.Error("clutter got into the Word document")
	}
	// Word calls the whole file "corrupted" if the document details hold a
	// field it does not know (this happened with dc:source).
	allowed := map[string]bool{"coreProperties": true, "category": true, "contentStatus": true, "created": true, "creator": true, "description": true,
		"identifier": true, "keywords": true, "language": true, "lastModifiedBy": true, "lastPrinted": true, "modified": true, "revision": true,
		"subject": true, "title": true, "version": true}
	dec := xml.NewDecoder(bytes.NewReader(z["docProps/core.xml"]))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && !allowed[se.Name.Local] {
			t.Errorf("document details have a field Word does not allow: %s", se.Name.Local)
		}
	}

	// Markdown.
	md, _ := os.ReadFile(filepath.Join(dir, "Coffee Growing Guide.md"))
	for _, w := range []string{"# Coffee Growing Guide", "## What you need", "- Good soil", "  - Banana", "1. Plant the seeds.", "> Coffee is a gift",
		"| Region | Tonnes | Code |", "[a list of varieties](" + srv.URL + "/varieties)", "](Page%20pictures/", "*A coffee farm in Sidama.*"} {
		if !strings.Contains(string(md), w) {
			t.Errorf("Markdown lacks %q", w)
		}
	}
	if pics, _ := os.ReadDir(filepath.Join(dir, "Page pictures")); len(pics) != 2 {
		t.Errorf("%d files in Page pictures, want 2", len(pics))
	}

	// PDF.
	if has(formats, "pdf") {
		b, err := os.ReadFile(filepath.Join(dir, "Coffee Growing Guide.pdf"))
		if err != nil || !bytes.HasPrefix(b, []byte("%PDF")) || len(b) < 5000 {
			t.Errorf("PDF missing or broken (%d bytes, %v)", len(b), err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".page-for-pdf.html")); err == nil {
			t.Error("the helper page for the PDF was left behind")
		}
		if left, _ := filepath.Glob(filepath.Join(dir, ".pdf-browser-*")); len(left) > 0 {
			t.Errorf("browser leftovers: %v", left)
		}
	}

	// Excel: numbers are numbers, codes with a leading zero stay text.
	x := readZip(t, filepath.Join(dir, "Tables.xlsx"))
	sheet := string(x["xl/worksheets/sheet1.xml"])
	if !strings.Contains(sheet, "<v>1250</v>") || !strings.Contains(sheet, "<v>980.5</v>") || !strings.Contains(sheet, ">007<") || !strings.Contains(sheet, ">Sidama<") {
		t.Errorf("Excel sheet content wrong: %s", sheet)
	}
	if !strings.Contains(string(x["xl/workbook.xml"]), `name="Yield by region"`) {
		t.Error("the sheet is not named after the table")
	}

	// CSV.
	c, _ := os.ReadFile(filepath.Join(dir, "Tables", "Table 1 - Yield by region.csv"))
	if !bytes.HasPrefix(c, []byte{0xEF, 0xBB, 0xBF}) || !bytes.Contains(c, []byte("Sidama,\"1,250\",007")) {
		t.Errorf("CSV = %q", c)
	}

	// Links list and sources.
	l, _ := os.ReadFile(filepath.Join(dir, "Links.csv"))
	if !bytes.Contains(l, []byte("About us")) || !bytes.Contains(l, []byte("/varieties")) {
		t.Errorf("Links.csv = %s", l)
	}
	src, _ := os.ReadFile(filepath.Join(dir, "Sources.csv"))
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(src, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil || len(rows) < 10 {
		t.Fatalf("Sources.csv has %d rows (%v)", len(rows), err)
	}
	if !strings.Contains(string(src), "Pictures\\farm-full.jpg") || !strings.Contains(string(src), "Page text (Word)") {
		t.Errorf("Sources.csv = %s", src)
	}

	// Saving again into the same folder adds to Sources.csv.
	r2 := Save(context.Background(), nil, p, Choice{Folder: dir, Tables: []int{0}, TableFormats: []string{"csv"}}, queue)
	src2, _ := os.ReadFile(filepath.Join(dir, "Sources.csv"))
	if len(r2.Problems) > 0 || strings.Count(string(src2), "\n") != strings.Count(string(src), "\n")+1 {
		t.Errorf("second save: problems %v; sources grew from %d to %d lines", r2.Problems, strings.Count(string(src), "\n"), strings.Count(string(src2), "\n"))
	}
}

func TestMissingPictureIsMentionedNotFatal(t *testing.T) {
	srv := site(t)
	p, err := Fetch(context.Background(), nil, srv.URL+"/broken-pic")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := Save(context.Background(), nil, p, Choice{Folder: dir, Text: true, Formats: []string{"docx"}}, func(Item, string) error { return nil })
	if len(r.Problems) != 1 || !strings.Contains(r.Problems[0], "1 of 2 pictures") {
		t.Fatalf("problems = %v", r.Problems)
	}
	doc := string(readZip(t, filepath.Join(dir, "Pictures.docx"))["word/document.xml"])
	if strings.Count(doc, "<w:drawing>") != 1 || !strings.Contains(doc, "[Picture: A lost picture]") {
		t.Error("the missing picture should be mentioned in its place")
	}
}

func TestSafeName(t *testing.T) {
	for in, want := range map[string]string{
		`What is "AI"? A guide: part 1/2`: "What is AI A guide part 1 2",
		"CON":                             "_CON",
		"   ...  ":                        "page",
		"Ends with dots...":               "Ends with dots",
	} {
		if got := SafeName(in, 80); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SafeName(strings.Repeat("a", 200), 80); len(got) != 80 {
		t.Errorf("long name kept %d letters", len(got))
	}
}

func TestBadCharactersCannotBreakTheFiles(t *testing.T) {
	p := &Page{URL: "http://x.test/?a=1&b=<2>", Title: "Bad \x01 & <letters>",
		Blocks: []Block{{Kind: KindPara, Runs: []Run{{Text: "Zero\x00width & <tags> \"quotes\" \x0b", Href: "http://x.test/?q=\"&x=<y>"}}}},
		Tables: []Table{{Caption: "A/B: [test]?", Rows: [][]string{{"<a>", "&"}, {"\x02", "x"}}, Header: true}}}
	dir := t.TempDir()
	if err := WriteDocx(filepath.Join(dir, "a.docx"), p, nil); err != nil {
		t.Fatal(err)
	}
	readZip(t, filepath.Join(dir, "a.docx"))
	if err := WriteXLSX(filepath.Join(dir, "a.xlsx"), p.Tables); err != nil {
		t.Fatal(err)
	}
	readZip(t, filepath.Join(dir, "a.xlsx"))
}

// The window finds a table in the text by its number; the first table is
// number 0, which must still be sent (it once went missing from the preview).
func TestFirstTableKeepsItsNumberForTheWindow(t *testing.T) {
	p, err := Parse("http://farm.test/guide/coffee", strings.NewReader(testpage.Article))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p.Blocks)
	if !strings.Contains(string(b), `"kind":"table","table":0`) && !regexp.MustCompile(`"kind":"table"[^}]*"table":0`).Match(b) {
		t.Fatalf("the first table's number is not in what the window gets: %s", b)
	}
}
