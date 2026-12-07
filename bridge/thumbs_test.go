package bridge

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"swiftget/video"
)

func TestPictureAndVideoThumbs(t *testing.T) {
	dir := t.TempDir()
	big := image.NewRGBA(image.Rect(0, 0, 1200, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 1200; x++ {
			big.Set(x, y, color.RGBA{uint8(x / 5), 120, 200, 255})
		}
	}
	p := filepath.Join(dir, "wide.png")
	var b bytes.Buffer
	png.Encode(&b, big)
	os.WriteFile(p, b.Bytes(), 0o644)
	out, err := pictureThumb(p)
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil || img.Bounds().Dx() != thumbWidth || img.Bounds().Dy() != 180 {
		t.Fatalf("%v %v", err, img.Bounds())
	}
	os.WriteFile(filepath.Join(dir, "fake.jpg"), []byte("not a picture"), 0o644)
	if _, err := pictureThumb(filepath.Join(dir, "fake.jpg")); err == nil {
		t.Fatal("a broken picture gave a thumbnail")
	}

	ff := video.Find().FFmpeg
	if ff == "" {
		t.Skip("ffmpeg not found")
	}
	v := filepath.Join(dir, "short film.mp4")
	if o, err := exec.Command(ff, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration=2", "-pix_fmt", "yuv420p", v).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, o)
	}
	out, err = videoThumb(v) // only 2 seconds long: taken from the start
	if err != nil {
		t.Fatal(err)
	}
	img, err = jpeg.Decode(bytes.NewReader(out))
	if err != nil || img.Bounds().Dx() != thumbWidth {
		t.Fatalf("%v %v", err, img.Bounds())
	}
}
