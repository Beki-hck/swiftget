package grab

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
)

// WriteDocx saves the main text as a Word document. pics maps a picture's
// web address to the file it was saved as (pictures not in pics are left out,
// with their description in their place).
func WriteDocx(dst string, p *Page, pics map[string]string) error {
	d := &docx{rels: []string{}, numbering: []string{}}
	var body strings.Builder

	body.WriteString(d.para("Title", []Run{{Text: p.Title}}))
	body.WriteString(d.para("Subtitle", []Run{{Text: "From " + p.URL, Href: p.URL}, {Text: " · saved " + time.Now().Format("2 January 2006")}}))

	firstH1 := true
	for _, b := range p.Blocks {
		switch b.Kind {
		case KindHeading:
			if b.Level == 1 && firstH1 && b.PlainText() == p.Title {
				firstH1 = false
				continue // already the title
			}
			lvl := b.Level
			if lvl < 1 || lvl > 6 {
				lvl = 2
			}
			body.WriteString(d.para(fmt.Sprintf("Heading%d", lvl), b.Runs))
		case KindPara:
			body.WriteString(d.para("", b.Runs))
		case KindQuote:
			body.WriteString(d.para("Quote", b.Runs))
		case KindItem:
			body.WriteString(d.item(b))
		case KindCode:
			for _, line := range strings.Split(b.Text, "\n") {
				body.WriteString(d.para("Code", []Run{{Text: line}}))
			}
		case KindRule:
			body.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="BFBFBF"/></w:pBdr></w:pPr></w:p>`)
		case KindImage:
			body.WriteString(d.picture(b, pics))
		case KindTable:
			if b.Table >= 0 && b.Table < len(p.Tables) {
				body.WriteString(d.table(p.Tables[b.Table]))
			}
		}
	}
	body.WriteString(`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1417" w:right="1417" w:bottom="1417" w:left="1417" w:header="708" w:footer="708" w:gutter="0"/></w:sectPr>`)

	doc := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><w:body>` + body.String() + `</w:body></w:document>`

	files := []zipFile{
		{"[Content_Types].xml", []byte(docxTypes)},
		{"_rels/.rels", []byte(docxRootRels)},
		{"docProps/core.xml", []byte(coreProps(p.Title, p.URL))},
		{"word/document.xml", []byte(doc)},
		{"word/styles.xml", []byte(docxStyles)},
		{"word/numbering.xml", []byte(d.numberingXML())},
		{"word/_rels/document.xml.rels", []byte(d.relsXML())},
	}
	files = append(files, d.media...)
	return writeZip(dst, files)
}

type zipFile struct {
	name string
	data []byte
}

func writeZip(dst string, files []zipFile) error {
	tmp := dst + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	for _, zf := range files {
		w, err := zw.Create(zf.name)
		if err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
		if _, err := w.Write(zf.data); err != nil {
			f.Close()
			os.Remove(tmp)
			return err
		}
	}
	if err := zw.Close(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

type docx struct {
	rels      []string // extra relationships (pictures, links)
	media     []zipFile
	numbering []string // <w:num> elements, one per numbered list
	listNum   map[int]int
	pics      int
}

// x makes text safe for XML: escapes it and drops characters XML forbids.
func x(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"':
			b.WriteString("&quot;")
		case r == 0x9 || r == 0xA || r == 0xD || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF):
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (d *docx) rel(kind, target string, external bool) string {
	id := fmt.Sprintf("rId%d", len(d.rels)+10)
	mode := ""
	if external {
		mode = ` TargetMode="External"`
	}
	d.rels = append(d.rels, fmt.Sprintf(`<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"%s/>`, id, kind, x(target), mode))
	return id
}

func (d *docx) runs(runs []Run) string {
	var b strings.Builder
	for _, r := range runs {
		var rpr strings.Builder
		if r.Href != "" {
			rpr.WriteString(`<w:rStyle w:val="Hyperlink"/>`)
		}
		// Word wants these in this exact order.
		if r.Code {
			rpr.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:cs="Consolas"/>`)
		}
		if r.Bold {
			rpr.WriteString(`<w:b/>`)
		}
		if r.Italic {
			rpr.WriteString(`<w:i/>`)
		}
		if r.Code {
			rpr.WriteString(`<w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/>`)
		}
		var t strings.Builder
		for i, line := range strings.Split(r.Text, "\n") {
			if i > 0 {
				t.WriteString(`<w:br/>`)
			}
			if line != "" {
				t.WriteString(`<w:t xml:space="preserve">` + x(line) + `</w:t>`)
			}
		}
		run := `<w:r>`
		if rpr.Len() > 0 {
			run += `<w:rPr>` + rpr.String() + `</w:rPr>`
		}
		run += t.String() + `</w:r>`
		if r.Href != "" {
			id := d.rel("hyperlink", r.Href, true)
			run = `<w:hyperlink r:id="` + id + `" w:history="1">` + run + `</w:hyperlink>`
		}
		b.WriteString(run)
	}
	return b.String()
}

func (d *docx) para(style string, runs []Run) string {
	ppr := ""
	if style != "" {
		ppr = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	return `<w:p>` + ppr + d.runs(runs) + `</w:p>`
}

func (d *docx) item(b Block) string {
	lvl := b.Level - 1
	if lvl < 0 {
		lvl = 0
	}
	if lvl > 8 {
		lvl = 8
	}
	num := 1 // bullets
	if b.Ordered {
		if d.listNum == nil {
			d.listNum = map[int]int{}
		}
		n, ok := d.listNum[b.List]
		if !ok {
			// Each numbered list starts again at 1.
			n = len(d.numbering) + 2
			d.numbering = append(d.numbering, fmt.Sprintf(`<w:num w:numId="%d"><w:abstractNumId w:val="1"/><w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride></w:num>`, n))
			d.listNum[b.List] = n
		}
		num = n
	}
	return fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="ListParagraph"/><w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr></w:pPr>%s</w:p>`, lvl, num, d.runs(b.Runs))
}

func (d *docx) picture(b Block, pics map[string]string) string {
	file := pics[b.Src]
	var data []byte
	var cfg image.Config
	var ext string
	if file != "" {
		if raw, err := os.ReadFile(file); err == nil {
			if c, format, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && c.Width > 0 && c.Height > 0 {
				switch format {
				case "png", "gif":
					data, cfg, ext = raw, c, format
				case "jpeg":
					data, cfg, ext = raw, c, "jpeg"
				}
			}
		}
	}
	if data == nil {
		// Not saved, or a kind of picture Word cannot show: leave a note.
		alt := b.Alt
		if alt == "" {
			alt = filepath.Base(urlPath(b.Src))
		}
		out := d.para("Caption", []Run{{Text: "[Picture: " + alt + "]", Href: b.Src}})
		if b.Caption != "" {
			out += d.para("Caption", []Run{{Text: b.Caption}})
		}
		return out
	}
	d.pics++
	name := fmt.Sprintf("image%d.%s", d.pics, ext)
	d.media = append(d.media, zipFile{"word/media/" + name, data})
	id := d.rel("image", "media/"+name, false)

	// Size: as on screen (96 dots per inch), at most the page width (16 cm).
	const emuPerPx = 9525
	const maxW = 5760000
	w, h := int64(cfg.Width)*emuPerPx, int64(cfg.Height)*emuPerPx
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	if h > 8640000 { // and at most 24 cm tall
		w = w * 8640000 / h
		h = 8640000
	}
	alt := x(b.Alt)
	drawing := fmt.Sprintf(`<w:p><w:pPr><w:jc w:val="center"/></w:pPr><w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">`+
		`<wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="Picture %d" descr="%s"/>`+
		`<wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr>`+
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic>`+
		`<pic:nvPicPr><pic:cNvPr id="%d" name="%s"/><pic:cNvPicPr/></pic:nvPicPr>`+
		`<pic:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>`+
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>`+
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`,
		w, h, d.pics, d.pics, alt, d.pics, name, id, w, h)
	if b.Caption != "" {
		drawing += d.para("Caption", []Run{{Text: b.Caption}})
	}
	return drawing
}

func (d *docx) table(t Table) string {
	cols := 0
	for _, r := range t.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return ""
	}
	var b strings.Builder
	if t.Caption != "" {
		b.WriteString(d.para("Caption", []Run{{Text: t.Caption}}))
	}
	b.WriteString(`<w:tbl><w:tblPr><w:tblW w:w="5000" w:type="pct"/><w:tblBorders>`)
	for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
		b.WriteString(`<w:` + side + ` w:val="single" w:sz="4" w:space="0" w:color="BFBFBF"/>`)
	}
	b.WriteString(`</w:tblBorders><w:tblCellMar><w:left w:w="80" w:type="dxa"/><w:right w:w="80" w:type="dxa"/></w:tblCellMar></w:tblPr><w:tblGrid>`)
	colW := 9000 / cols
	for i := 0; i < cols; i++ {
		b.WriteString(fmt.Sprintf(`<w:gridCol w:w="%d"/>`, colW))
	}
	b.WriteString(`</w:tblGrid>`)
	for ri, row := range t.Rows {
		head := ri == 0 && t.Header
		b.WriteString(`<w:tr>`)
		if head {
			b.WriteString(`<w:trPr><w:tblHeader/></w:trPr>`)
		}
		for ci := 0; ci < cols; ci++ {
			cell := ""
			if ci < len(row) {
				cell = row[ci]
			}
			shade := ""
			if head {
				shade = `<w:shd w:val="clear" w:color="auto" w:fill="E8EEF7"/>`
			}
			b.WriteString(fmt.Sprintf(`<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/>%s</w:tcPr><w:p><w:pPr><w:spacing w:before="40" w:after="40"/></w:pPr>%s</w:p></w:tc>`,
				colW, shade, d.runs([]Run{{Text: cell, Bold: head}})))
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
	b.WriteString(`<w:p/>`) // Word needs a paragraph between tables and after the last one
	return b.String()
}

func (d *docx) relsXML() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>` +
		strings.Join(d.rels, "") + `</Relationships>`
}

func (d *docx) numberingXML() string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	bullets := []string{"•", "◦", "▪"}
	for abs, ordered := range []bool{false, true} {
		b.WriteString(fmt.Sprintf(`<w:abstractNum w:abstractNumId="%d"><w:multiLevelType w:val="hybridMultilevel"/>`, abs))
		for l := 0; l < 9; l++ {
			fmtName, text := "bullet", bullets[l%3]
			if ordered {
				fmtName, text = []string{"decimal", "lowerLetter", "lowerRoman"}[l%3], fmt.Sprintf("%%%d.", l+1)
			}
			b.WriteString(fmt.Sprintf(`<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%s"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr></w:lvl>`,
				l, fmtName, text, 720*(l+1)))
		}
		b.WriteString(`</w:abstractNum>`)
	}
	b.WriteString(`<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>`)
	b.WriteString(strings.Join(d.numbering, ""))
	b.WriteString(`</w:numbering>`)
	return b.String()
}

func coreProps(title, source string) string {
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<dc:title>` + x(title) + `</dc:title><dc:description>Saved from ` + x(source) + `</dc:description><dc:creator>SwiftGet</dc:creator>` +
		`<dcterms:created xsi:type="dcterms:W3CDTF">` + now + `</dcterms:created></cp:coreProperties>`
}

const docxTypes = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
	`<Default Extension="xml" ContentType="application/xml"/>` +
	`<Default Extension="png" ContentType="image/png"/><Default Extension="jpeg" ContentType="image/jpeg"/><Default Extension="gif" ContentType="image/gif"/>` +
	`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
	`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
	`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` +
	`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`

const docxRootRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/></Relationships>`

func headingStyle(n int, size int, color string) string {
	return fmt.Sprintf(`<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:uiPriority w:val="9"/><w:qFormat/>`+
		`<w:pPr><w:keepNext/><w:spacing w:before="%d" w:after="80"/><w:outlineLvl w:val="%d"/></w:pPr><w:rPr><w:b/><w:color w:val="%s"/><w:sz w:val="%d"/></w:rPr></w:style>`,
		n, n, 360-n*30, n-1, color, size)
}

var docxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:eastAsia="Calibri" w:cs="Calibri"/><w:sz w:val="22"/><w:lang w:val="en-US"/></w:rPr></w:rPrDefault>` +
	`<w:pPrDefault><w:pPr><w:spacing w:after="140" w:line="276" w:lineRule="auto"/></w:pPr></w:pPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Title"><w:name w:val="Title"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:after="60"/></w:pPr><w:rPr><w:color w:val="1F2A44"/><w:sz w:val="48"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Subtitle"><w:name w:val="Subtitle"/><w:basedOn w:val="Normal"/><w:next w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:after="240"/></w:pPr><w:rPr><w:color w:val="6B7385"/><w:sz w:val="18"/></w:rPr></w:style>` +
	headingStyle(1, 36, "1F2A44") + headingStyle(2, 30, "1F2A44") + headingStyle(3, 26, "2B3A5C") +
	headingStyle(4, 24, "2B3A5C") + headingStyle(5, 22, "2B3A5C") + headingStyle(6, 22, "4A5468") +
	`<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:pBdr><w:left w:val="single" w:sz="18" w:space="8" w:color="9DB8E0"/></w:pBdr><w:ind w:left="567"/></w:pPr><w:rPr><w:i/><w:color w:val="404858"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Code"><w:name w:val="Code"/><w:basedOn w:val="Normal"/><w:pPr><w:shd w:val="clear" w:color="auto" w:fill="F2F2F2"/><w:spacing w:after="0" w:line="240" w:lineRule="auto"/></w:pPr><w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas" w:cs="Consolas"/><w:sz w:val="19"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="Caption"><w:name w:val="caption"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:jc w:val="center"/></w:pPr><w:rPr><w:i/><w:color w:val="6B7385"/><w:sz w:val="18"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="ListParagraph"><w:name w:val="List Paragraph"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:spacing w:after="60"/><w:contextualSpacing/></w:pPr></w:style>` +
	`<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/><w:rPr><w:color w:val="1F5FBF"/><w:u w:val="single"/></w:rPr></w:style>` +
	`</w:styles>`
