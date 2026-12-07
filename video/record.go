package video

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"swiftget/internal/proc"

	"swiftget/engine"
)

// Record records a live stream with ffmpeg into out (an MPEG-TS file, which
// plays even when it is cut off) until stop is closed or the stream ends.
// Picture and sound may come as separate streams (several links).
// progress is told the size so far and how many seconds were recorded.
func (e *Engine) Record(ctx context.Context, v engine.Video, links []engine.VideoLink, out string, stop <-chan struct{}, progress func(size int64, secs float64)) error {
	t := e.Tools
	if t.FFmpeg == "" {
		return errors.New("Recording a live stream needs ffmpeg, which was not found.")
	}
	if len(links) == 0 {
		return errors.New("The site gave no live stream to record.")
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y"}
	for _, l := range links {
		if l.URL == "" {
			return errors.New("The site gave no address for the live stream.")
		}
		var hdr strings.Builder
		for k, val := range l.Headers {
			if k == "" || strings.ContainsAny(k+val, "\r\n") {
				continue
			}
			hdr.WriteString(k + ": " + val + "\r\n")
		}
		if v.Cookie != "" && !strings.ContainsAny(v.Cookie, "\r\n") && sameHost(l.URL, v.Page) {
			hdr.WriteString("Cookie: " + v.Cookie + "\r\n")
		}
		if hdr.Len() > 0 {
			args = append(args, "-headers", hdr.String())
		}
		// Keep trying when the site is slow to give the next piece.
		args = append(args, "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "10", "-i", l.URL)
	}
	for i := range links {
		args = append(args, "-map", strconv.Itoa(i))
	}
	args = append(args, "-c", "copy", "-f", "mpegts", "-progress", "pipe:1", "-nostats", out)
	cmd := exec.CommandContext(ctx, t.FFmpeg, args...)
	proc.Guard(cmd) // stopping ends every copy it started
	hidden(cmd)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return errors.New("ffmpeg did not start: " + err.Error())
	}
	finished := make(chan struct{})
	go func() {
		select {
		case <-stop:
			_, _ = io.WriteString(stdin, "q") // ffmpeg ends the file properly
		case <-finished:
		}
	}()
	sc := bufio.NewScanner(pipe)
	var size int64
	var secsDone float64
	for sc.Scan() {
		k, val, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok {
			continue
		}
		switch k {
		case "total_size":
			if n, err := strconv.ParseInt(val, 10, 64); err == nil {
				size = n
			}
		case "out_time_us":
			if us, err := strconv.ParseInt(val, 10, 64); err == nil && us > 0 {
				secsDone = float64(us) / 1e6
			}
		case "progress":
			progress(size, secsDone)
		}
	}
	err = cmd.Wait()
	close(finished)
	_ = stdin.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	fi, serr := os.Stat(out)
	if serr != nil || fi.Size() == 0 {
		if err != nil {
			return errors.New("The live stream could not be recorded: " + firstLine(errb.String()))
		}
		return errors.New("The live stream gave nothing to record.")
	}
	// Stopped by the person, or the stream ended or broke off: keep what was recorded.
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return "ffmpeg stopped"
	}
	return s
}

func sameHost(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	return err1 == nil && err2 == nil && ua.Hostname() != "" && strings.EqualFold(ua.Hostname(), ub.Hostname())
}
