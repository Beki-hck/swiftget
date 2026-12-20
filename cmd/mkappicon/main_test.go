package main

import (
	"bytes"
	"image"
	"math"
	"os"
	"strings"
	"testing"
)

func isIce(img *image.NRGBA, x, y int) bool {
	c := img.NRGBAAt(x, y)
	return c.A > 200 && c.R > 110 && c.B > 170
}

// runs counts the separate light blue pieces along row y.
func runs(img *image.NRGBA, y int) int {
	n, in := 0, false
	for x := 0; x < img.Rect.Dx(); x++ {
		now := isIce(img, x, y)
		if now && !in {
			n++
		}
		in = now
	}
	return n
}

// The logo is whole and clear at every size: three separate lines at the
// top, one below where they have joined, the same left and right.
func TestLogo(t *testing.T) {
	for _, s := range []int{16, 20, 24, 32, 48, 64, 128, 256} {
		img := tile(s)
		ice := 0
		for y := 0; y < s; y++ {
			for x := 0; x < s; x++ {
				if isIce(img, x, y) {
					ice++
				}
				a, b := img.NRGBAAt(x, y), img.NRGBAAt(s-1-x, y)
				if math.Abs(float64(a.R)-float64(b.R)) > 3 {
					t.Fatalf("%d px: not the same left and right at %d,%d", s, x, y)
				}
			}
		}
		if f := float64(ice) / float64(s*s); f < .1 || f > .5 {
			t.Errorf("%d px: the logo covers %.0f%% of the icon", s, f*100)
		}
		if n := runs(img, s*20/100); n != 3 {
			t.Errorf("%d px: %d lines at the top, want 3", s, n)
		}
		if n := runs(img, s*58/100); n != 1 {
			t.Errorf("%d px: %d lines where they have joined, want 1", s, n)
		}
		if c := img.NRGBAAt(0, 0); c.A > 60 {
			t.Errorf("%d px: the corner must be rounded off (alpha %d)", s, c.A)
		}
	}
}

// Telegram shows the bot's picture as a circle: all of the logo is inside it.
func TestBotPictureInsideCircle(t *testing.T) {
	img := botPicture(256)
	ice := 0
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			if img.NRGBAAt(x, y).A != 255 {
				t.Fatal("the bot picture must fill its square")
			}
			if isIce(img, x, y) {
				ice++
				if math.Hypot(float64(x)-127.5, float64(y)-127.5) > 128*.92 {
					t.Fatalf("the logo reaches out of the circle at %d,%d", x, y)
				}
			}
		}
	}
	if ice < 256*256/20 {
		t.Errorf("the logo is missing (%d pixels)", ice)
	}
}

// The window and the phone page show the same logo as the icon.
func TestSameLogoEverywhere(t *testing.T) {
	for _, f := range []string{"../../frontend/dist/index.html", "../../bridge/remote.html"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), Streams) {
			t.Errorf("%s does not have the logo's lines", f)
		}
	}
}

// The version Windows shows (Properties > Details) is the one in main.go: run
// `go run ./cmd/mkappicon` after changing it.
func TestVersionInsideTheExes(t *testing.T) {
	v := appVersion("../../main.go")
	var want []byte
	for _, r := range "FileVersion\x00\x00" { // the second \x00 fills up to the next 4 bytes
		want = append(want, byte(r), 0)
	}
	for _, r := range v + "\x00" {
		want = append(want, byte(r), 0)
	}
	for _, f := range []string{"../../rsrc_windows_amd64.syso", "../setup/rsrc_windows_amd64.syso"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(b, want) {
			t.Errorf("%s does not say version %s: run go run ./cmd/mkappicon", f, v)
		}
		if strings.Contains(f, "setup") != bytes.Contains(b, []byte("Common-Controls")) {
			t.Errorf("%s: the manifest is only for the setup program", f)
		}
	}
}
