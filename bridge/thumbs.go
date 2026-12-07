package bridge

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"swiftget/internal/proc"
	"sync"
	"syscall"
	"time"

	_ "image/gif"
	_ "image/png"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"swiftget/engine"
	"swiftget/video"
)

// Thumbnails: a small picture of a finished video or picture, shown in the
// panel on the right. Made once and kept in <data>\thumbs.

const thumbWidth = 360

var thumbMu sync.Mutex // one at a time (ffmpeg is heavy)

// Thumb gives a small picture of a finished video or picture as a data: link
// ("" = none: not finished, not a video or picture, or it could not be read).
func (a *App) Thumb(id string) string {
	d, ok := a.m.Get(id)
	if !ok || d.Status != engine.StatusDone || d.SavedAs == "" || d.Torrent != nil {
		return ""
	}
	cat := engine.Category(d.FileName)
	if cat != "Videos" && cat != "Pictures" {
		return ""
	}
	fi, err := os.Stat(d.SavedAs)
	if err != nil || fi.IsDir() {
		return ""
	}
	h := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d", d.SavedAs, fi.Size(), fi.ModTime().UnixNano())))
	cache := filepath.Join(a.m.DataDir(), "thumbs", hex.EncodeToString(h[:10])+".jpg")
	thumbMu.Lock()
	defer thumbMu.Unlock()
	b, err := os.ReadFile(cache)
	if err != nil {
		if cat == "Pictures" {
			b, err = pictureThumb(d.SavedAs)
		} else {
			b, err = videoThumb(d.SavedAs)
		}
		if err != nil || len(b) == 0 {
			return ""
		}
		_ = os.MkdirAll(filepath.Dir(cache), 0o755)
		_ = os.WriteFile(cache, b, 0o644)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
}

// pictureThumb makes a small JPEG of a picture (JPEG, PNG, GIF, WebP).
func pictureThumb(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if cfg, _, err := image.DecodeConfig(f); err != nil || cfg.Width*cfg.Height > 80_000_000 {
		return nil, fmt.Errorf("not a picture SwiftGet can read")
	}
	_, _ = f.Seek(0, 0)
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	return shrink(src)
}

func shrink(src image.Image) ([]byte, error) {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("empty picture")
	}
	if w > thumbWidth {
		h = h * thumbWidth / w
		w = thumbWidth
	}
	if h > thumbWidth {
		w = w * thumbWidth / h
		h = thumbWidth
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	var out bytes.Buffer
	err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 82})
	return out.Bytes(), err
}

// videoThumb takes one picture from a few seconds into a video with ffmpeg
// (from the very start for short ones).
func videoThumb(path string) ([]byte, error) {
	ff := video.Find().FFmpeg
	if ff == "" {
		return nil, fmt.Errorf("ffmpeg not found")
	}
	for _, at := range []string{"5", "0"} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-loglevel", "error", "-ss", at, "-i", path,
			"-frames:v", "1", "-vf", fmt.Sprintf("scale='min(%d,iw)':-2", thumbWidth), "-f", "image2", "-c:v", "mjpeg", "-q:v", "4", "pipe:1")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		proc.Guard(cmd) // stopping ends every copy it started
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		cancel()
		if err == nil && out.Len() > 0 {
			return out.Bytes(), nil
		}
		if err != nil && strings.Contains(errb.String(), "No such file") {
			return nil, err
		}
	}
	return nil, fmt.Errorf("no picture in this video")
}
