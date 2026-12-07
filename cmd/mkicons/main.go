// mkicons draws the extension's toolbar icons (extension/icons/*.png):
// a dark rounded tile with an ice-blue arrow pointing down onto a line.
//
//	go run ./cmd/mkicons
package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"strconv"
)

var (
	tile   = color.NRGBA{0x23, 0x2a, 0x39, 0xff}
	accent = color.NRGBA{0x7f, 0xb8, 0xff, 0xff}
)

// shape says what colour the point (x, y in 0..1) has, or nil for nothing.
func shape(x, y float64) *color.NRGBA {
	// arrow shaft, head, and the line under it
	if x >= 0.43 && x <= 0.57 && y >= 0.18 && y <= 0.52 {
		return &accent
	}
	if y >= 0.42 && y <= 0.68 && math.Abs(x-0.5) <= (0.68-y)*1.05 {
		return &accent
	}
	if x >= 0.24 && x <= 0.76 && y >= 0.75 && y <= 0.83 {
		return &accent
	}
	// rounded tile
	r := 0.2
	cx := math.Max(r, math.Min(1-r, x))
	cy := math.Max(r, math.Min(1-r, y))
	if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
		return &tile
	}
	return nil
}

func draw(n int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	const ss = 8 // smooth edges: 8x8 samples per pixel
	for py := 0; py < n; py++ {
		for px := 0; px < n; px++ {
			var r, g, b, a float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					c := shape((float64(px)+(float64(sx)+0.5)/ss)/float64(n), (float64(py)+(float64(sy)+0.5)/ss)/float64(n))
					if c != nil {
						r += float64(c.R)
						g += float64(c.G)
						b += float64(c.B)
						a++
					}
				}
			}
			if a > 0 {
				img.SetNRGBA(px, py, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(255 * a / ss / ss)})
			}
		}
	}
	return img
}

func main() {
	dir := filepath.Join("extension", "icons")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Fatal(err)
	}
	for _, n := range []int{16, 32, 48, 128} {
		f, err := os.Create(filepath.Join(dir, strconv.Itoa(n)+".png"))
		if err != nil {
			log.Fatal(err)
		}
		if err := png.Encode(f, draw(n)); err != nil {
			log.Fatal(err)
		}
		f.Close()
	}
}
