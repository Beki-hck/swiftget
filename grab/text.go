package grab

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"swiftget/internal/proc"
	"syscall"
	"time"
)

// WriteMarkdown saves the main text as Markdown. pics maps a picture's web
// address to its file name relative to the Markdown file.
func WriteMarkdown(dst string, p *Page, pics map[string]string) error {
	var b strings.Builder
	b.WriteString("# " + mdEscape(p.Title) + "\n\n")
	b.WriteString("Source: <" + p.URL + ">  \nSaved: " + time.Now().Format("2 January 2006, 15:04") + "\n\n")
	firstH1 := true
	prevItem := false
	for _, bl := range p.Blocks {
		if bl.Kind != KindItem && prevItem {
			b.WriteString("\n")
		}
		prevItem = bl.Kind == KindItem
		switch bl.Kind {
		case KindHeading:
			if bl.Level == 1 && firstH1 && bl.PlainText() == p.Title {
				firstH1 = false
				continue
			}
			lvl := bl.Level
			if lvl < 1 {
				lvl = 2
			}
			b.WriteString(strings.Repeat("#", lvl) + " " + mdRuns(bl.Runs) + "\n\n")
		case KindPara:
			b.WriteString(mdRuns(bl.Runs) + "\n\n")
		case KindQuote:
			b.WriteString("> " + strings.ReplaceAll(mdRuns(bl.Runs), "\n", "\n> ") + "\n\n")
		case KindItem:
			ind := strings.Repeat("  ", max(bl.Level-1, 0))
			mark := "-"
			if bl.Ordered {
				mark = "1."
			}
			b.WriteString(ind + mark + " " + strings.ReplaceAll(mdRuns(bl.Runs), "\n", " ") + "\n")
		case KindCode:
			b.WriteString("```\n" + bl.Text + "\n```\n\n")
		case KindRule:
			b.WriteString("---\n\n")
		case KindImage:
			src := bl.Src
			if f, ok := pics[bl.Src]; ok {
				src = filepath.ToSlash(f)
				src = strings.ReplaceAll(src, " ", "%20")
			}
			b.WriteString("![" + mdEscape(bl.Alt) + "](" + src + ")\n")
			if bl.Caption != "" {
				b.WriteString("*" + mdEscape(bl.Caption) + "*\n")
			}
			b.WriteString("\n")
		case KindTable:
			if bl.Table >= 0 && bl.Table < len(p.Tables) {
				b.WriteString(mdTable(p.Tables[bl.Table]) + "\n")
			}
		}
	}
	return os.WriteFile(dst, []byte(b.String()), 0o644)
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var mdSpecial = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`)

func mdEscape(s string) string { return mdSpecial.Replace(s) }

func mdRuns(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		t := r.Text
		if r.Code {
			t = "`" + strings.ReplaceAll(t, "`", "'") + "`"
		} else {
			t = mdEscape(t)
		}
		lead := t[:len(t)-len(strings.TrimLeft(t, " "))]
		trail := t[len(strings.TrimRight(t, " ")):]
		core := strings.TrimSpace(t)
		if core != "" {
			if r.Bold {
				core = "**" + core + "**"
			}
			if r.Italic {
				core = "*" + core + "*"
			}
			if r.Href != "" {
				core = "[" + core + "](" + r.Href + ")"
			}
		}
		b.WriteString(lead + core + trail)
	}
	return strings.ReplaceAll(b.String(), "\n", "  \n")
}

func mdTable(t Table) string {
	cols := 0
	for _, r := range t.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	cell := func(s string) string { return strings.ReplaceAll(mdEscape(s), "|", `\|`) }
	var b strings.Builder
	if t.Caption != "" {
		b.WriteString("*" + mdEscape(t.Caption) + "*\n\n")
	}
	rows := t.Rows
	head := make([]string, cols)
	if t.Header {
		copy(head, rows[0])
		rows = rows[1:]
	}
	line := func(r []string) {
		b.WriteString("|")
		for i := 0; i < cols; i++ {
			v := ""
			if i < len(r) {
				v = r[i]
			}
			b.WriteString(" " + cell(v) + " |")
		}
		b.WriteString("\n")
	}
	line(head)
	b.WriteString("|" + strings.Repeat(" --- |", cols) + "\n")
	for _, r := range rows {
		line(r)
	}
	return b.String()
}

// WriteHTML saves the main text as a clean, printable web page (used to make
// the PDF). pics maps picture addresses to file names next to it.
func WriteHTML(dst string, p *Page, pics map[string]string) error {
	e := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html><html><head><meta charset="utf-8"><title>` + e(p.Title) + `</title><style>
@page { size: A4; margin: 22mm 20mm; }
body { font: 11pt/1.5 "Segoe UI", Calibri, sans-serif; color: #1c2230; max-width: 170mm; margin: 0 auto; }
h1 { font-size: 22pt; color: #1f2a44; margin: 0 0 4pt; } h2 { font-size: 16pt; color: #1f2a44; margin: 18pt 0 6pt; }
h3, h4, h5, h6 { font-size: 13pt; color: #2b3a5c; margin: 14pt 0 4pt; }
h1, h2, h3, h4, h5, h6 { break-after: avoid; }
.src { color: #6b7385; font-size: 9pt; margin-bottom: 16pt; } a { color: #1f5fbf; }
blockquote { margin: 8pt 0 8pt 12pt; padding-left: 10pt; border-left: 3px solid #9db8e0; color: #404858; font-style: italic; }
pre { background: #f2f2f2; padding: 8pt; font: 9pt Consolas, monospace; white-space: pre-wrap; }
code { background: #f2f2f2; font: 9.5pt Consolas, monospace; }
figure { margin: 10pt 0; text-align: center; break-inside: avoid; } img { max-width: 100%; max-height: 220mm; }
figcaption, .cap { color: #6b7385; font-size: 9pt; font-style: italic; text-align: center; }
table { border-collapse: collapse; width: 100%; margin: 8pt 0 12pt; font-size: 9.5pt; }
th, td { border: 1px solid #bfbfbf; padding: 3pt 5pt; text-align: left; vertical-align: top; } th { background: #e8eef7; }
hr { border: 0; border-top: 1px solid #bfbfbf; }
</style></head><body>`)
	b.WriteString(`<h1>` + e(p.Title) + `</h1><div class="src">From <a href="` + e(p.URL) + `">` + e(p.URL) + `</a> · saved ` + time.Now().Format("2 January 2006") + `</div>`)
	firstH1 := true
	var stack []string // open lists
	closeTo := func(depth int) {
		for len(stack) > depth {
			b.WriteString("</" + stack[len(stack)-1] + ">")
			stack = stack[:len(stack)-1]
		}
	}
	lastList := 0
	for _, bl := range p.Blocks {
		if bl.Kind != KindItem {
			closeTo(0)
		}
		switch bl.Kind {
		case KindHeading:
			if bl.Level == 1 && firstH1 && bl.PlainText() == p.Title {
				firstH1 = false
				continue
			}
			lvl := bl.Level
			if lvl < 1 || lvl > 6 {
				lvl = 2
			}
			if lvl == 1 {
				lvl = 2 // one big title per document
			}
			b.WriteString(fmt.Sprintf("<h%d>%s</h%d>", lvl, htmlRuns(bl.Runs), lvl))
		case KindPara:
			b.WriteString("<p>" + htmlRuns(bl.Runs) + "</p>")
		case KindQuote:
			b.WriteString("<blockquote>" + htmlRuns(bl.Runs) + "</blockquote>")
		case KindItem:
			tag := "ul"
			if bl.Ordered {
				tag = "ol"
			}
			if len(stack) >= bl.Level && bl.Level > 0 && bl.List != lastList && len(stack) == bl.Level {
				closeTo(bl.Level - 1) // a new list at the same depth
			}
			closeTo(bl.Level)
			for len(stack) < bl.Level {
				b.WriteString("<" + tag + ">")
				stack = append(stack, tag)
			}
			lastList = bl.List
			b.WriteString("<li>" + htmlRuns(bl.Runs) + "</li>")
		case KindCode:
			b.WriteString("<pre>" + e(bl.Text) + "</pre>")
		case KindRule:
			b.WriteString("<hr>")
		case KindImage:
			src := bl.Src
			if f, ok := pics[bl.Src]; ok {
				src = (&url.URL{Path: filepath.ToSlash(f)}).String()
			}
			b.WriteString(`<figure><img src="` + e(src) + `" alt="` + e(bl.Alt) + `">`)
			if bl.Caption != "" {
				b.WriteString("<figcaption>" + e(bl.Caption) + "</figcaption>")
			}
			b.WriteString("</figure>")
		case KindTable:
			if bl.Table >= 0 && bl.Table < len(p.Tables) {
				t := p.Tables[bl.Table]
				b.WriteString("<table>")
				if t.Caption != "" {
					b.WriteString("<caption class=cap>" + e(t.Caption) + "</caption>")
				}
				for i, r := range t.Rows {
					cellTag := "td"
					if i == 0 && t.Header {
						cellTag = "th"
					}
					b.WriteString("<tr>")
					for _, c := range r {
						b.WriteString("<" + cellTag + ">" + e(c) + "</" + cellTag + ">")
					}
					b.WriteString("</tr>")
				}
				b.WriteString("</table>")
			}
		}
	}
	closeTo(0)
	b.WriteString("</body></html>")
	return os.WriteFile(dst, []byte(b.String()), 0o644)
}

func htmlRuns(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		t := strings.ReplaceAll(html.EscapeString(r.Text), "\n", "<br>")
		if r.Code {
			t = "<code>" + t + "</code>"
		}
		if r.Bold {
			t = "<b>" + t + "</b>"
		}
		if r.Italic {
			t = "<i>" + t + "</i>"
		}
		if r.Href != "" {
			t = `<a href="` + html.EscapeString(r.Href) + `">` + t + "</a>"
		}
		b.WriteString(t)
	}
	return b.String()
}

// Browser finds Chrome or Edge, which turn the clean page into a PDF.
// Edge comes with every Windows 10 and 11.
func Browser() string {
	var list []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
		if d := os.Getenv(env); d != "" {
			list = append(list,
				filepath.Join(d, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(d, `Microsoft\Edge\Application\msedge.exe`))
		}
	}
	for _, p := range list {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// WritePDF prints a saved page (from WriteHTML) to PDF with Chrome or Edge,
// out of sight. work is a folder for the browser's temporary files.
func WritePDF(ctx context.Context, htmlFile, dst, work string) error {
	exe := Browser()
	if exe == "" {
		return errors.New("making a PDF needs Chrome or Microsoft Edge, and neither was found")
	}
	abs, err := filepath.Abs(htmlFile)
	if err != nil {
		return err
	}
	dstAbs, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	// A profile of its own, so it never touches (or waits for) your open Chrome.
	prof, err := os.MkdirTemp(work, ".pdf-browser-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(prof)
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	page := (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(abs)}).String()
	cmd := exec.CommandContext(ctx, exe, "--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check",
		"--disable-extensions", "--user-data-dir="+prof, "--no-pdf-header-footer", "--print-to-pdf="+dstAbs, page)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // no black window
	proc.Guard(cmd)                                                                     // stopping ends every copy it started
	out, err := cmd.CombinedOutput()
	if st, e2 := os.Stat(dstAbs); e2 == nil && st.Size() > 0 {
		return nil
	}
	if err == nil {
		err = errors.New("no file came out")
	}
	return fmt.Errorf("could not make the PDF: %v %s", err, strings.TrimSpace(string(out)))
}
