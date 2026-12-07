package grab

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "golang.org/x/image/webp" // many sites send WebP pictures; Word needs PNG/JPEG
)

// Choice is what the user ticked in the Grab box.
type Choice struct {
	Folder       string   `json:"folder"`
	Items        []int    `json:"items"`        // indexes in Page.Items
	Text         bool     `json:"text"`         // save the main text as a document
	Formats      []string `json:"formats"`      // "docx", "pdf", "md"
	Tables       []int    `json:"tables"`       // indexes in Page.Tables
	TableFormats []string `json:"tableFormats"` // "xlsx", "csv"
	Offline      bool     `json:"offline"`      // also save an offline copy of the pages
	// OnProgress is told how the saving goes (it may be nil).
	OnProgress func(SaveProgress) `json:"-"`
}

// SaveProgress is how far saving has come: what is being made, and how many
// of its parts are done.
type SaveProgress struct {
	Stage string `json:"stage"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

func (ch Choice) report(stage string, done, total int) {
	if ch.OnProgress != nil {
		ch.OnProgress(SaveProgress{Stage: stage, Done: done, Total: total})
	}
}

// Result says what was saved.
type Result struct {
	Folder   string   `json:"folder"`
	Saved    []string `json:"saved"`    // files written now (full paths)
	Queued   int      `json:"queued"`   // files added to the download list
	Problems []string `json:"problems"` // what did not work, in plain words
	Start    string   `json:"start"`    // the offline copy's first page ("" if none)
}

// Queue adds a file to SwiftGet's download list, into dir. A file host's
// page (it.HostPage) waits there for its real link from Chrome.
type Queue func(it Item, dir string) error

// Folder names for each kind of item.
var kindFolder = map[string]string{
	ItemImage: "Pictures", ItemVideo: "Videos", ItemDocument: "Documents", ItemFile: "Files",
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Save does what the user chose: files go to the download list (into
// sub-folders), the text and tables are written now, and Sources.csv lists
// where everything came from.
func Save(ctx context.Context, c *http.Client, p *Page, ch Choice, queue Queue) Result {
	r := Result{Folder: ch.Folder}
	if err := os.MkdirAll(ch.Folder, 0o755); err != nil {
		r.Problems = append(r.Problems, "Cannot create the folder: "+err.Error())
		return r
	}
	type source struct{ what, file, from string }
	sources := []source{}
	base := SafeName(p.Title, 80)

	// Files to download.
	var links []Item
	for _, i := range ch.Items {
		if i < 0 || i >= len(p.Items) {
			continue
		}
		it := p.Items[i]
		if it.Kind == ItemLink {
			links = append(links, it)
			continue
		}
		sub := kindFolder[it.Kind]
		if it.Set != "" {
			sub = "" // the parts of a game (or other set) go together in the folder itself
		}
		dir := filepath.Join(ch.Folder, sub)
		if err := queue(it, dir); err != nil {
			r.Problems = append(r.Problems, it.Name+": "+err.Error())
			continue
		}
		r.Queued++
		sources = append(sources, source{kindName(it.Kind), filepath.Join(sub, it.Name), it.URL})
	}

	// Links: a list (they are pages, not files).
	if len(links) > 0 {
		f := filepath.Join(ch.Folder, "Links.csv")
		rows := [][]string{{"Text", "Link", "Site"}}
		for _, l := range links {
			rows = append(rows, []string{l.Text, l.URL, l.Host})
		}
		if err := WriteCSV(f, Table{Rows: rows, Header: true}); err != nil {
			r.Problems = append(r.Problems, "Links list: "+err.Error())
		} else {
			r.Saved = append(r.Saved, f)
			sources = append(sources, source{"List of links", "Links.csv", p.URL})
		}
	}

	// The main text, with its pictures saved next to it.
	if ch.Text && len(p.Blocks) > 0 && len(ch.Formats) > 0 {
		picDir := filepath.Join(ch.Folder, "Page pictures")
		pics, probs := savePictures(ctx, c, p, picDir, func(d, t int) { ch.report("Pictures for the document", d, t) })
		r.Problems = append(r.Problems, probs...)
		rel := map[string]string{}
		for u, f := range pics {
			rel[u], _ = filepath.Rel(ch.Folder, f)
			sources = append(sources, source{"Picture in the text", rel[u], u})
		}
		if has(ch.Formats, "docx") {
			ch.report("Word document", 0, 1)
			f := filepath.Join(ch.Folder, base+".docx")
			if err := WriteDocx(f, p, pics); err != nil {
				r.Problems = append(r.Problems, "Word document: "+err.Error())
			} else {
				r.Saved = append(r.Saved, f)
				sources = append(sources, source{"Page text (Word)", filepath.Base(f), p.URL})
			}
		}
		if has(ch.Formats, "md") {
			f := filepath.Join(ch.Folder, base+".md")
			if err := WriteMarkdown(f, p, rel); err != nil {
				r.Problems = append(r.Problems, "Markdown: "+err.Error())
			} else {
				r.Saved = append(r.Saved, f)
				sources = append(sources, source{"Page text (Markdown)", filepath.Base(f), p.URL})
			}
		}
		if has(ch.Formats, "pdf") {
			ch.report("PDF", 0, 1)
			f := filepath.Join(ch.Folder, base+".pdf")
			h := filepath.Join(ch.Folder, ".page-for-pdf.html")
			err := WriteHTML(h, p, rel)
			if err == nil {
				err = WritePDF(ctx, h, f, ch.Folder)
			}
			os.Remove(h)
			if err != nil {
				r.Problems = append(r.Problems, "PDF: "+err.Error())
			} else {
				r.Saved = append(r.Saved, f)
				sources = append(sources, source{"Page text (PDF)", filepath.Base(f), p.URL})
			}
		}
		if len(pics) == 0 {
			os.Remove(picDir) // only if empty
		}
	}

	// Tables.
	var tabs []Table
	for _, i := range ch.Tables {
		if i >= 0 && i < len(p.Tables) {
			tabs = append(tabs, p.Tables[i])
		}
	}
	if len(tabs) > 0 && has(ch.TableFormats, "xlsx") {
		f := filepath.Join(ch.Folder, "Tables.xlsx")
		if err := WriteXLSX(f, tabs); err != nil {
			r.Problems = append(r.Problems, "Excel tables: "+err.Error())
		} else {
			r.Saved = append(r.Saved, f)
			sources = append(sources, source{fmt.Sprintf("Tables (%d, Excel)", len(tabs)), "Tables.xlsx", p.URL})
		}
	}
	if len(tabs) > 0 && has(ch.TableFormats, "csv") {
		dir := filepath.Join(ch.Folder, "Tables")
		if err := os.MkdirAll(dir, 0o755); err == nil {
			for k, t := range tabs {
				name := fmt.Sprintf("Table %d.csv", k+1)
				if t.Caption != "" {
					name = fmt.Sprintf("Table %d - %s.csv", k+1, SafeName(t.Caption, 50))
				}
				f := filepath.Join(dir, name)
				if err := WriteCSV(f, t); err != nil {
					r.Problems = append(r.Problems, "Table "+fmt.Sprint(k+1)+": "+err.Error())
					continue
				}
				r.Saved = append(r.Saved, f)
				sources = append(sources, source{"Table (CSV)", filepath.Join("Tables", name), p.URL})
			}
		}
	}

	// An offline copy of the pages.
	if ch.Offline && len(p.Sources) > 0 {
		start, probs, err := Offline(ctx, c, p.Sources, filepath.Join(ch.Folder, "Offline copy"), func(d, t int) { ch.report("Offline copy", d, t) })
		r.Problems = append(r.Problems, probs...)
		if err != nil {
			r.Problems = append(r.Problems, "Offline copy: "+err.Error())
		} else {
			r.Start = start
			r.Saved = append(r.Saved, start)
			for _, src := range p.Sources {
				sources = append(sources, source{"Page (offline copy)", "Offline copy", src.URL})
			}
		}
	}

	// Where everything came from (added to, if this folder was used before).
	if len(sources) > 0 {
		f := filepath.Join(ch.Folder, "Sources.csv")
		var rows [][]string
		if old, err := os.ReadFile(f); err == nil {
			rows, _ = csv.NewReader(bytes.NewReader(bytes.TrimPrefix(old, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
		}
		if len(rows) == 0 {
			rows = [][]string{{"What", "File (in this folder)", "From", "Page", "Saved"}}
		}
		when := time.Now().Format("2006-01-02 15:04")
		for _, s := range sources {
			rows = append(rows, []string{s.what, s.file, s.from, p.URL, when})
		}
		if err := WriteCSV(f, Table{Rows: rows, Header: true}); err == nil {
			r.Saved = append(r.Saved, f)
		}
	}
	return r
}

func kindName(k string) string {
	switch k {
	case ItemImage:
		return "Picture"
	case ItemVideo:
		return "Video or sound"
	case ItemDocument:
		return "Document"
	}
	return "File"
}

// MaxPicture is the largest picture saved for the document.
const MaxPicture = 25 << 20

// savePictures downloads the pictures of the main text (4 at a time).
// Pictures Word cannot show (WebP and others) are turned into PNG.
func savePictures(ctx context.Context, c *http.Client, p *Page, dir string, report func(done, total int)) (map[string]string, []string) {
	var want []string
	seen := map[string]bool{}
	for _, b := range p.Blocks {
		if b.Kind == KindImage && !seen[b.Src] {
			seen[b.Src] = true
			want = append(want, b.Src)
		}
	}
	if len(want) > 300 {
		want = want[:300]
	}
	out := map[string]string{}
	if len(want) == 0 {
		return out, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return out, []string{"Cannot create the pictures folder: " + err.Error()}
	}
	if c == nil {
		c = &http.Client{Timeout: 45 * time.Second}
	}
	var mu sync.Mutex
	var failed, finished int
	report(0, len(want))
	tick := func() { mu.Lock(); finished++; n := finished; mu.Unlock(); report(n, len(want)) }
	used := map[string]bool{}
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, u := range want {
		wg.Add(1)
		go func(i int, u string) {
			defer wg.Done()
			defer tick()
			sem <- struct{}{}
			defer func() { <-sem }()
			data, err := fetchPicture(ctx, c, u, p.URL)
			if err != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			name := SafeName(strings.TrimSuffix(nameOf(u), path.Ext(nameOf(u))), 60)
			ext := ""
			if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
				switch format {
				case "jpeg":
					ext = ".jpg"
				case "png", "gif":
					ext = "." + format
				default:
					// Turn it into PNG so Word and every viewer can show it.
					if img, _, err := image.Decode(bytes.NewReader(data)); err == nil {
						var b bytes.Buffer
						if png.Encode(&b, img) == nil {
							data, ext = b.Bytes(), ".png"
						}
					}
				}
			}
			if ext == "" {
				ext = strings.ToLower(path.Ext(nameOf(u)))
				if ext == "" || len(ext) > 5 {
					ext = ".img"
				}
			}
			mu.Lock()
			file := fmt.Sprintf("%02d %s%s", i+1, name, ext)
			for k := 2; used[strings.ToLower(file)]; k++ {
				file = fmt.Sprintf("%02d %s (%d)%s", i+1, name, k, ext)
			}
			used[strings.ToLower(file)] = true
			mu.Unlock()
			full := filepath.Join(dir, file)
			if os.WriteFile(full, data, 0o644) != nil {
				mu.Lock()
				failed++
				mu.Unlock()
				return
			}
			mu.Lock()
			out[u] = full
			mu.Unlock()
		}(i, u)
	}
	wg.Wait()
	var probs []string
	if failed > 0 {
		probs = append(probs, fmt.Sprintf("%d of %d pictures in the text could not be downloaded; the document mentions them instead.", failed, len(want)))
	}
	return out, probs
}

func fetchPicture(ctx context.Context, c *http.Client, u, referer string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", BrowserAgent)
	req.Header.Set("Referer", referer) // some sites only show pictures to their own pages
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/*;q=0.8,*/*;q=0.5")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxPicture+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPicture || len(data) == 0 {
		return nil, fmt.Errorf("too big or empty")
	}
	return data, nil
}
