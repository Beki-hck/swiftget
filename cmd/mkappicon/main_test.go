package main

import (
	"math"
	"os"
	"testing"
)

// The swallow is drawn whole at every size inside the rounded tile, and the
// bot picture (the owner's picture) keeps the bird inside Telegram's circle.
func TestLogo(t *testing.T) {
	if p := parsePath(Bird); len(p) != 1 || len(p[0]) < 100 {
		t.Fatalf("the bird path: %d shapes", len(p))
	}
	for _, s := range []int{16, 32, 256} {
		img := tile(s)
		blue := 0
		for y := 0; y < s; y++ {
			for x := 0; x < s; x++ {
				c := img.NRGBAAt(x, y)
				if c.R > 220 && c.G > 220 && c.B > 220 {
					blue++
				}
			}
		}
		if f := float64(blue) / float64(s*s); f < .04 || f > .5 {
			t.Errorf("%d px: the swift covers %.0f%% of the icon", s, f*100)
		}
		if c := img.NRGBAAt(0, 0); c.A > 40 {
			t.Errorf("%d px: the corner must be rounded off (alpha %d)", s, c.A)
		}
	}
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(botSource); err != nil {
		t.Skip("no " + botSource + " (the bot picture is not part of the public code)")
	}
	img := botPicture(256)
	if c := img.NRGBAAt(4, 4); c.R > 100 || c.B < 90 {
		t.Errorf("the bot picture's corner must be the slate blue, got %v", c)
	}
	white := 0
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			if c := img.NRGBAAt(x, y); c.R > 140 && math.Hypot(float64(x)-128, float64(y)-128) < 128*.95 {
				white++
			}
		}
	}
	if white < 256*256/50 {
		t.Errorf("the swallow is not inside the round bot picture (%d white pixels)", white)
	}
}
