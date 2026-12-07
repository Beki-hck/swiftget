// mkappicon draws SwiftGet's logo (the owner's swallow: white on slate blue)
// and writes:
//
//	tray/swiftget.ico            the icon by the clock and of the window
//	rsrc_windows_amd64.syso      the icon inside SwiftGet.exe (Explorer, taskbar)
//	cmd/setup/rsrc_windows_amd64.syso   the same for SwiftGet-Setup.exe
//	extension/icons/*.png        the Chrome extension's icons
//	design/swiftget-bot.png      512 px Telegram bot picture (only when design/swallow-picture.webp is there)
//	test-output/icon-256.png     to look at
//
// Run: go run ./cmd/mkappicon
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

var (
	slate = color.NRGBA{0x41, 0x57, 0x75, 0xff} // the blue of the owner's picture
	white = color.NRGBA{0xff, 0xff, 0xff, 0xff}
)

// Bird is the outline of the swallow in the owner's picture
// (design/swallow-picture.webp), redrawn with smooth curves, in the
// picture's own pixels (1200 x 1920).
const Bird = "M262 661 C300 645 345 640 380 650 C395 640 400 610 430 580 C540 490 870 500 1075 652 C950 632 760 640 600 735 C600 790 640 832 741 856 C880 905 1000 990 1086 1087 C980 1000 830 910 682 914 C660 960 700 1060 950 1322 C800 1220 620 1000 528 925 C480 1000 520 1300 588 1446 C420 1290 285 1080 295 880 C298 820 315 775 334 757 C318 715 300 690 262 661Z"

type pt struct{ x, y float64 }

// parsePath reads an SVG path of absolute M, L, C and Z commands into
// polygons (curves cut into short straight pieces).
func parsePath(d string) [][]pt {
	f := strings.FieldsFunc(d, func(r rune) bool { return r == ' ' || r == ',' })
	var toks []string
	for _, s := range f { // split "C33.6" into "C", "33.6"
		for len(s) > 0 {
			if strings.ContainsRune("MLCZ", rune(s[0])) {
				toks = append(toks, s[:1])
				s = s[1:]
				continue
			}
			i := strings.IndexAny(s, "MLCZ")
			if i < 0 {
				i = len(s)
			}
			toks = append(toks, s[:i])
			s = s[i:]
		}
	}
	num := func(i *int) float64 {
		v, err := strconv.ParseFloat(toks[*i], 64)
		if err != nil {
			log.Fatalf("path: %q", toks[*i])
		}
		*i++
		return v
	}
	var polys [][]pt
	var cur []pt
	cmd := ""
	for i := 0; i < len(toks); {
		if strings.ContainsRune("MLCZ", rune(toks[i][0])) {
			cmd = toks[i]
			i++
		}
		switch cmd {
		case "M":
			if len(cur) > 0 {
				polys = append(polys, cur)
			}
			cur = []pt{{num(&i), num(&i)}}
			cmd = "L"
		case "L":
			cur = append(cur, pt{num(&i), num(&i)})
		case "C":
			p0 := cur[len(cur)-1]
			p1, p2, p3 := pt{num(&i), num(&i)}, pt{num(&i), num(&i)}, pt{num(&i), num(&i)}
			for k := 1; k <= 24; k++ {
				t := float64(k) / 24
				u := 1 - t
				cur = append(cur, pt{u*u*u*p0.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
					u*u*u*p0.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y})
			}
		case "Z":
			polys = append(polys, cur)
			cur = nil
		}
	}
	if len(cur) > 0 {
		polys = append(polys, cur)
	}
	return polys
}

// bird places the swallow in the box x, y, size (it fills a 64 unit box
// the same way as in design/logos.html).
func bird(x, y, size float64) [][]pt {
	k := size / 64
	var out [][]pt
	for _, poly := range parsePath(Bird) {
		var q []pt
		for _, p := range poly {
			q = append(q, pt{x + ((p.x-250)*.0625+4)*k, y + ((p.y-500)*.0625+2)*k})
		}
		out = append(out, q)
	}
	return out
}

// roundRect is a rounded square as a polygon.
func roundRect(x, y, w, h, r float64) []pt {
	var p []pt
	corner := func(cx, cy, from float64) {
		for k := 0; k <= 12; k++ {
			a := (from + 90*float64(k)/12) * math.Pi / 180
			p = append(p, pt{cx + r*math.Cos(a), cy + r*math.Sin(a)})
		}
	}
	corner(x+w-r, y+r, -90)
	corner(x+w-r, y+h-r, 0)
	corner(x+r, y+h-r, 90)
	corner(x+r, y+r, 180)
	return p
}

type layer struct {
	polys [][]pt
	c     color.NRGBA
}

// paint fills the layers in order into a size x size picture. Coordinates are
// in pixels; edges are smoothed (16 rows per pixel, exact across a row).
func paint(size int, layers []layer) *image.NRGBA {
	const ss = 16
	n := size
	type rgba struct{ r, g, b, a float64 }
	buf := make([]rgba, n*n)
	for _, l := range layers {
		cov := make([]float64, n*n)
		for py := 0; py < n; py++ {
			for sy := 0; sy < ss; sy++ {
				y := float64(py) + (float64(sy)+.5)/ss
				var xs []float64
				for _, poly := range l.polys {
					for i := range poly {
						a, b := poly[i], poly[(i+1)%len(poly)]
						if (a.y <= y) != (b.y <= y) {
							xs = append(xs, a.x+(y-a.y)/(b.y-a.y)*(b.x-a.x))
						}
					}
				}
				sort.Float64s(xs)
				for i := 0; i+1 < len(xs); i += 2 { // even-odd
					x0, x1 := math.Max(xs[i], 0), math.Min(xs[i+1], float64(n))
					for px := int(x0); px < n && float64(px) < x1; px++ {
						lo, hi := math.Max(x0, float64(px)), math.Min(x1, float64(px+1))
						if hi > lo {
							cov[py*n+px] += (hi - lo) / ss
						}
					}
				}
			}
		}
		for i, c := range cov {
			if c <= 0 {
				continue
			}
			c = math.Min(c, 1)
			d := &buf[i]
			a := c + d.a*(1-c)
			d.r = (float64(l.c.R)*c + d.r*d.a*(1-c)) / a
			d.g = (float64(l.c.G)*c + d.g*d.a*(1-c)) / a
			d.b = (float64(l.c.B)*c + d.b*d.a*(1-c)) / a
			d.a = a
		}
	}
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for i, d := range buf {
		img.SetNRGBA(i%n, i/n, color.NRGBA{uint8(d.r + .5), uint8(d.g + .5), uint8(d.b + .5), uint8(d.a*255 + .5)})
	}
	return img
}

// tile is the app icon: the white swallow on a slate-blue rounded square.
// Small icons get a bigger bird (less room around it) so it stays clear.
func tile(size int) *image.NRGBA {
	s := float64(size)
	pad := .11
	if size <= 24 {
		pad = .02
	} else if size <= 48 {
		pad = .06
	}
	return paint(size, []layer{
		{[][]pt{roundRect(0, 0, s, s, s*15/64)}, slate},
		{bird(s*pad, s*pad, s*(1-2*pad)), white},
	})
}

// botPicture is the Telegram bot's picture: the owner's picture itself, cut to
// a square around the bird (Telegram shows it as a circle).
// botSource is the picture it is cut from; it is not part of the public code,
// so without it the bot picture is simply not made.
const botSource = "design/swallow-picture.webp"

func botPicture(size int) *image.NRGBA {
	f, err := os.Open(botSource)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	src, _, err := image.Decode(f)
	if err != nil {
		log.Fatal(err)
	}
	// A square canvas in the picture's own blue (taken from inside the
	// picture, away from its edges), with the picture in the middle, roomy
	// enough that the wing and tail tips stay inside Telegram's circle.
	const cx, cy, side = 674, 977, 1360
	bg := color.NRGBAModel.Convert(src.At(40, 40)).(color.NRGBA)
	canvas := image.NewNRGBA(image.Rect(0, 0, side, side))
	for i := 0; i < len(canvas.Pix); i += 4 {
		copy(canvas.Pix[i:], []byte{bg.R, bg.G, bg.B, 255})
	}
	b := src.Bounds()
	inner := image.Rect(b.Min.X+8, b.Min.Y+8, b.Max.X-8, b.Max.Y-8) // skip the picture's border
	at := image.Pt(side/2-cx, side/2-cy)
	xdraw.Copy(canvas, inner.Min.Add(at), src, inner, xdraw.Src, nil)
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	xdraw.CatmullRom.Scale(out, out.Bounds(), canvas, canvas.Bounds(), xdraw.Src, nil)
	return out
}

// dib is an icon picture in the old format (all Windows versions read it).
func dib(img *image.NRGBA) []byte {
	n := img.Rect.Dx()
	var buf bytes.Buffer
	hdr := []any{uint32(40), int32(n), int32(2 * n), uint16(1), uint16(32), uint32(0), uint32(0), int32(0), int32(0), uint32(0), uint32(0)}
	for _, v := range hdr {
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	for y := n - 1; y >= 0; y-- {
		for x := 0; x < n; x++ {
			c := img.NRGBAAt(x, y)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	stride := ((n + 31) / 32) * 4
	buf.Write(make([]byte, stride*n)) // AND mask: all shown (alpha decides)
	return buf.Bytes()
}

func writePNG(path string, img image.Image) {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
}

func main() {
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 256}
	var pics [][]byte
	for _, s := range sizes {
		img := tile(s)
		if s == 256 {
			var b bytes.Buffer
			_ = png.Encode(&b, img)
			pics = append(pics, b.Bytes())
		} else {
			pics = append(pics, dib(img))
		}
	}
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	off := 6 + 16*len(sizes)
	for i, s := range sizes {
		w := byte(s)
		if s == 256 {
			w = 0
		}
		out.Write([]byte{w, w, 0, 0})
		_ = binary.Write(&out, binary.LittleEndian, []uint16{1, 32})
		_ = binary.Write(&out, binary.LittleEndian, []uint32{uint32(len(pics[i])), uint32(off)})
		off += len(pics[i])
	}
	for _, p := range pics {
		out.Write(p)
	}
	if err := os.WriteFile("tray/swiftget.ico", out.Bytes(), 0o644); err != nil {
		log.Fatal(err)
	}
	res := syso(out.Bytes())
	for _, p := range []string{"rsrc_windows_amd64.syso", "cmd/setup/rsrc_windows_amd64.syso"} {
		if err := os.WriteFile(p, res, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	for _, s := range []int{16, 32, 48, 128} {
		writePNG("extension/icons/"+strconv.Itoa(s)+".png", tile(s))
	}
	if _, err := os.Stat(botSource); err == nil {
		writePNG("design/swiftget-bot.png", botPicture(512))
	}
	_ = os.MkdirAll("test-output", 0o755)
	writePNG("test-output/icon-256.png", tile(256))
}
