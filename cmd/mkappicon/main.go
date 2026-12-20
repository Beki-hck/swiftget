// mkappicon draws SwiftGet's logo ("Streams": three lines joining into one
// download arrow, light blue on graphite)
// and writes:
//
//	tray/swiftget.ico            the icon by the clock and of the window
//	rsrc_windows_amd64.syso      the icon inside SwiftGet.exe (Explorer, taskbar)
//	cmd/setup/rsrc_windows_amd64.syso   the same for SwiftGet-Setup.exe
//	extension/icons/*.png        the Chrome extension's icons
//	design/swiftget-bot.png      512 px Telegram bot picture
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
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	graphite = color.NRGBA{0x20, 0x21, 0x25, 0xff} // the window's raised panels
	edge     = color.NRGBA{0x3d, 0x40, 0x46, 0xff} // a thin rim, so the tile shows on a dark taskbar
	ice      = color.NRGBA{0xa8, 0xc7, 0xff, 0xff} // the window's accent
)

// Streams is the logo's lines in a 64 unit box, drawn with a round pen
// strokeWidth wide. The same lines are in frontend/dist/index.html and
// bridge/remote.html (a test checks this).
const (
	Streams     = "M32 8 L32 55 M12 8 L12 13 C12 27 32 25 32 39 M52 8 L52 13 C52 27 32 25 32 39 M18.5 42.5 L32 56 L45.5 42.5"
	strokeWidth = 6.6
)

type pt struct{ x, y float64 }

// parsePath reads an SVG path of absolute M, L, C and Z commands into lines
// of points (curves cut into short straight pieces).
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

// streams is the logo in the box x, y, size: every short piece of its lines
// as a pill shape. paint fills what is inside any of them, so they join.
func streams(x, y, size float64) [][]pt {
	k := size / 64
	r := strokeWidth / 2 * k
	var out [][]pt
	for _, line := range parsePath(Streams) {
		for i := 1; i < len(line); i++ {
			a := pt{x + line[i-1].x*k, y + line[i-1].y*k}
			b := pt{x + line[i].x*k, y + line[i].y*k}
			out = append(out, pill(a, b, r))
		}
	}
	return out
}

// pill is a straight line from a to b drawn with a round pen of radius r.
func pill(a, b pt, r float64) []pt {
	dir := math.Atan2(b.y-a.y, b.x-a.x)
	var p []pt
	for k := 0; k <= 24; k++ {
		t := dir - math.Pi/2 + math.Pi*float64(k)/24
		p = append(p, pt{b.x + r*math.Cos(t), b.y + r*math.Sin(t)})
	}
	for k := 0; k <= 24; k++ {
		t := dir + math.Pi/2 + math.Pi*float64(k)/24
		p = append(p, pt{a.x + r*math.Cos(t), a.y + r*math.Sin(t)})
	}
	return p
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

// cross is where a row crosses the side of a shape, and which way that side goes.
type cross struct {
	x    float64
	turn int
}

type layer struct {
	polys [][]pt
	c     color.NRGBA
}

// paint fills the layers in order into a size x size picture. Coordinates are
// in pixels; edges are smoothed (16 rows per pixel, exact across a row).
// Shapes of one layer that lie over each other count as one shape.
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
				var xs []cross
				for _, poly := range l.polys {
					for i := range poly {
						a, b := poly[i], poly[(i+1)%len(poly)]
						if (a.y <= y) != (b.y <= y) {
							turn := 1
							if a.y > b.y {
								turn = -1
							}
							xs = append(xs, cross{a.x + (y-a.y)/(b.y-a.y)*(b.x-a.x), turn})
						}
					}
				}
				sort.Slice(xs, func(i, j int) bool { return xs[i].x < xs[j].x })
				in := 0
				for i := 0; i+1 < len(xs); i++ {
					if in += xs[i].turn; in == 0 { // outside every shape
						continue
					}
					x0, x1 := math.Max(xs[i].x, 0), math.Min(xs[i+1].x, float64(n))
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

// tile is the app icon: the light blue lines on a rounded graphite square.
// Small icons get a bigger logo (less room around it) so it stays clear.
func tile(size int) *image.NRGBA {
	s := float64(size)
	pad := .1
	if size <= 24 {
		pad = .03
	} else if size <= 48 {
		pad = .07
	}
	rim := math.Max(s/64, .75)
	return paint(size, []layer{
		{[][]pt{roundRect(0, 0, s, s, s*15/64)}, edge},
		{[][]pt{roundRect(rim, rim, s-2*rim, s-2*rim, s*15/64-rim)}, graphite},
		{streams(s*pad, s*pad, s*(1-2*pad)), ice},
	})
}

// botPicture is the Telegram bot's picture: a full graphite square (Telegram
// cuts it to a circle), with the logo well inside that circle.
func botPicture(size int) *image.NRGBA {
	s := float64(size)
	return paint(size, []layer{
		{[][]pt{{{0, 0}, {s, 0}, {s, s}, {0, s}}}, graphite},
		{streams(s*.2, s*.2, s*.6), ice},
	})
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

// appVersion reads SwiftGet's version from main.go.
func appVersion(mainGo string) string {
	b, err := os.ReadFile(mainGo)
	if err != nil {
		log.Fatal(err)
	}
	m := regexp.MustCompile(`const version = "(.+)"`).FindSubmatch(b)
	if m == nil {
		log.Fatal("no version in " + mainGo)
	}
	return string(m[1])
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
	v := appVersion("main.go")
	for p, res := range map[string][]byte{
		"rsrc_windows_amd64.syso": syso(out.Bytes(), resource{16, 1, versionInfo(v, "SwiftGet download manager", "SwiftGet.exe")}),
		"cmd/setup/rsrc_windows_amd64.syso": syso(out.Bytes(), resource{16, 1, versionInfo(v, "SwiftGet setup", "SwiftGet-Setup.exe")},
			resource{24, 1, []byte(setupManifest)}),
	} {
		if err := os.WriteFile(p, res, 0o644); err != nil {
			log.Fatal(err)
		}
	}
	for _, s := range []int{16, 32, 48, 128} {
		writePNG("extension/icons/"+strconv.Itoa(s)+".png", tile(s))
	}
	_ = os.MkdirAll("design", 0o755)
	writePNG("design/swiftget-bot.png", botPicture(512))
	_ = os.MkdirAll("test-output", 0o755)
	writePNG("test-output/icon-256.png", tile(256))
}
