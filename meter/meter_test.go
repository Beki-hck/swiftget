package meter

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func waitFor(t *testing.T, what string, ok func() bool) {
	for i := 0; i < 200; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}

func TestMeterShowsOnTopAndHides(t *testing.T) {
	// Measure like SwiftGet does: in real screen pixels (Windows scales the
	// numbers down for programs that do not say they handle text size).
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	_, _, _ = pSetThreadDpiAwareness.Call(^uintptr(3))
	mt, err := Start(0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer mt.Close()
	if mt.Visible() {
		t.Fatal("shown before anything downloads")
	}
	mt.Set(true, "1.2 MB/s", "3 downloading · 42%", 42)
	waitFor(t, "not shown", mt.Visible)
	if !mt.OnTop() {
		t.Fatal("not on top of other windows")
	}
	x, y, w, h := mt.Place()
	if w < 100 || h < 30 || x < 0 || y < 0 {
		t.Fatalf("place %d,%d %dx%d", x, y, w, h)
	}
	// The size fits the screen's text size (it was cut off on a 150% screen).
	if sc := mt.scale(); int32(w) != px(baseW, sc) || int32(h) != px(baseH, sc) {
		t.Fatalf("size %dx%d, want %dx%d for scale %.2f", w, h, px(baseW, sc), px(baseH, sc), sc)
	}
	// Windows paints the window a moment after it shows: look until it is drawn.
	var img image.Image
	bright, accent := 0, 0
	count := func() bool {
		p, err := mt.Picture()
		if err != nil {
			t.Fatal(err)
		}
		img, bright, accent = p, 0, 0
		b := p.Bounds()
		for yy := b.Min.Y; yy < b.Max.Y; yy++ {
			for xx := b.Min.X; xx < b.Max.X; xx++ {
				r, g, bl, _ := p.At(xx, yy).RGBA()
				if r>>8 > 200 && g>>8 > 200 && bl>>8 > 200 {
					bright++ // the speed's letters
				}
				if r>>8 == 0x7f && g>>8 == 0xb8 && bl>>8 == 0xff {
					accent++ // the bar
				}
			}
		}
		return bright >= 30 && accent >= 20
	}
	for end := time.Now().Add(2 * time.Second); !count() && time.Now().Before(end); {
		time.Sleep(50 * time.Millisecond)
	}
	if bright < 30 || accent < 20 {
		t.Fatalf("drawing looks empty: %d light pixels, %d bar pixels", bright, accent)
	}
	if dir := os.Getenv("SWIFTGET_SHOTS"); dir != "" {
		f, _ := os.Create(filepath.Join(dir, "meter.png"))
		png.Encode(f, img)
		f.Close()
	}
	mt.Set(false, "", "", -1)
	waitFor(t, "not hidden", func() bool { return !mt.Visible() })

	// Left off the screen (another monitor gone): back to the corner.
	m2, err := Start(-5000, -5000)
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if x2, y2, _, _ := m2.Place(); x2 < 0 || y2 < 0 {
		t.Fatalf("off the screen at %d,%d", x2, y2)
	}
}
