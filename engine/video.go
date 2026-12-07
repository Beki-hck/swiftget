package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Videos (YouTube and 1,000+ other sites). A video is one download in the
// list, but it can be two "streams" on the site: the picture and the sound.
// yt-dlp (through VideoTool) finds their real links; SwiftGet downloads each
// one with many connections like any file, one after the other, then ffmpeg
// joins them into one file. The links run out after some hours, so each time
// the video starts (or resumes) they are asked for again. Sites that only send
// a video in small pieces are downloaded by yt-dlp itself ("whole").

// Video is what was chosen for a video download (saved with the list).
type Video struct {
	Page      string   `json:"page"`                // the video's page (the link the user pasted)
	Title     string   `json:"title,omitempty"`     // shown while it waits
	Height    int      `json:"height,omitempty"`    // best picture up to this many lines (0 = the best there is)
	Audio     string   `json:"audio,omitempty"`     // "mp3" or "m4a": only the sound
	Subs      []string `json:"subs,omitempty"`      // subtitle languages to save next to it
	Thumb     bool     `json:"thumb,omitempty"`     // also save the picture shown before it plays
	From      float64  `json:"from,omitempty"`      // keep only from here (seconds) ...
	To        float64  `json:"to,omitempty"`        // ... to here (0 = to the end)
	Cookie    string   `json:"-"`                   // login cookies for the page (from the browser; never saved)
	Cookies   string   `json:"-"`                   // the same sign-in for yt-dlp (cookies.txt text; never saved)
	Referer   string   `json:"referer,omitempty"`   // the page it was watched on (from Chrome)
	UserAgent string   `json:"userAgent,omitempty"` // Chrome's name for itself
	Live      bool     `json:"live,omitempty"`      // a live stream: recorded from now until "Stop recording"
	Minutes   int      `json:"minutes,omitempty"`   // live: stop by itself after this many minutes (0 = when stopped)

	// Filled in by SwiftGet.
	Formats string    `json:"formats,omitempty"` // the streams chosen the first time ("137+140"), so a resume gets the same ones
	Streams []VStream `json:"streams,omitempty"`
	Step    int       `json:"step,omitempty"` // the stream being downloaded
	Whole   bool      `json:"whole,omitempty"`
	// Live: recording started (a recording left by a closed SwiftGet is saved next start).
	Recorded bool      `json:"recorded,omitempty"`
	Started  time.Time `json:"started,omitempty"`
}

// VStream is one stream of a video.
type VStream struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // "video", "audio" or "both"
	Ext  string `json:"ext"`
	Size int64  `json:"size"` // 0 = not known
	Done bool   `json:"done,omitempty"`
}

// VideoLink is a stream's real link, as yt-dlp found it.
type VideoLink struct {
	ID      string
	Kind    string
	Ext     string
	URL     string
	Size    int64
	Headers map[string]string
	Whole   bool // only in pieces: yt-dlp downloads it itself
}

// VideoTool is what the engine needs from yt-dlp and ffmpeg (package video).
type VideoTool interface {
	// Resolve gives the streams' links (fresh each time).
	Resolve(ctx context.Context, v Video) ([]VideoLink, error)
	// Fetch lets yt-dlp download the whole video itself into out
	// (for videos only sent in pieces), telling how far it is.
	Fetch(ctx context.Context, v Video, out string, progress func(done, total int64)) error
	// Finish makes the final file from the downloaded streams: joins them,
	// cuts the chosen piece, turns sound into MP3, saves subtitles and the
	// picture next to it. outBase is the path without its extension; it
	// returns the file made. A problem with the extras is returned as note.
	Finish(ctx context.Context, v Video, files []string, outBase string) (out, note string, err error)
}

var errNoVideoTool = &fatalError{"Video downloads need yt-dlp, which was not found. Open Settings to see how to get it."}

// streamPart is where stream i of a video is kept until it is joined.
func streamPart(d *Download, i int) string {
	return filepath.Join(d.Dir, fmt.Sprintf("%s.s%d%s", d.FileName, i, partSuffix))
}

// partPath is the unfinished file of a download (for a video: of the stream
// being downloaded).
func partPath(d *Download) string {
	if d.Video != nil && !d.Video.Whole {
		return streamPart(d, d.Video.Step)
	}
	return filepath.Join(d.Dir, d.FileName+partSuffix)
}

// allParts lists every unfinished file a download may have on disk.
func allParts(d *Download) []string {
	out := []string{filepath.Join(d.Dir, d.FileName+partSuffix)}
	if d.Video != nil {
		for i := range d.Video.Streams {
			out = append(out, streamPart(d, i))
		}
		out = append(out, filepath.Join(d.Dir, d.FileName+".join"+partSuffix))
		out = append(out, liveOut(d))
	}
	return out
}

// runVideo downloads a video's streams and joins them. On success d.SavedAs
// is set (run then checks and scans it like any file).
func (j *job) runVideo() error {
	m, d := j.m, j.d
	tool := m.opt.Video
	if tool == nil {
		return errNoVideoTool
	}
	m.mu.Lock()
	ctx := j.ctx
	if d.SavedAs != "" {
		m.mu.Unlock()
		if exists(d.SavedAs) {
			return nil
		}
		m.mu.Lock()
		d.SavedAs, d.SHA256, d.Segments = "", "", nil
		d.Video.Step, d.Video.Streams = 0, nil
	}
	v := *d.Video
	v.Streams = append([]VStream(nil), d.Video.Streams...)
	d.Note = "Asking the site for the video…"
	m.mu.Unlock()

	var links []VideoLink
	err := j.withRetry(ctx, func() error {
		var e error
		links, e = tool.Resolve(ctx, v)
		return e
	})
	if err != nil {
		return err
	}
	if len(links) == 0 {
		return &fatalError{"The site gave no video to download."}
	}
	// Sizes the site did not say: ask the server (so the list can show the
	// total and the time left from the start).
	for i := range links {
		if l := &links[i]; l.Size <= 0 && !l.Whole && l.URL != "" {
			hdr := extraHeaders{UserAgent: l.Headers["User-Agent"], Referer: l.Headers["Referer"]}
			if info, err := probe(ctx, m.client, l.URL, hdr); err == nil && info.Size > 0 {
				l.Size = info.Size
			}
		}
	}
	whole := false
	ids := make([]string, len(links))
	for i, l := range links {
		whole = whole || l.Whole
		ids[i] = l.ID
	}

	m.mu.Lock()
	same := d.Video.Formats == strings.Join(ids, "+") && len(d.Video.Streams) == len(links) && d.Video.Whole == whole
	if !same {
		// First start (or the site changed its streams): start from the first one.
		for i := range d.Video.Streams {
			_ = os.Remove(streamPart(d, i))
		}
		d.Video.Formats = strings.Join(ids, "+")
		d.Video.Whole = whole
		d.Video.Streams = nil
		for _, l := range links {
			d.Video.Streams = append(d.Video.Streams, VStream{ID: l.ID, Kind: l.Kind, Ext: l.Ext, Size: l.Size})
		}
		d.Video.Step = 0
		d.Segments = nil
	}
	d.Note = ""
	m.mu.Unlock()
	m.requestSave()

	var files []string
	if v.Live {
		f, err := j.recordLive(v, links)
		if err != nil {
			return err
		}
		files = []string{f}
	} else if whole {
		f, err := j.fetchWhole(v)
		if err != nil {
			return err
		}
		files = []string{f}
	} else {
		for i := range links {
			m.mu.Lock()
			if d.Video.Step > i {
				m.mu.Unlock()
				files = append(files, streamPart(d, i))
				continue
			}
			l := links[i]
			d.URL = l.URL
			d.UserAgent = l.Headers["User-Agent"]
			d.Referer = l.Headers["Referer"]
			d.relinked = true // a fresh link to the same stream: carry on where it stopped
			if v.Cookie != "" {
				if u := hostOfURL(l.URL); u != "" && u == d.CookieHost {
					d.Cookie = v.Cookie
				}
			}
			j.empty, j.eofDone = false, false
			m.mu.Unlock()
			if err := j.prepare(); err != nil {
				return err
			}
			if err := j.download(); err != nil {
				return err
			}
			m.mu.Lock()
			done := j.empty || j.eofDone || d.complete()
			f := j.file
			j.file = nil
			m.mu.Unlock()
			if f != nil {
				_ = f.Sync()
				_ = f.Close()
			}
			if !done {
				return errors.New("the video stream stopped before it was complete")
			}
			m.mu.Lock()
			d.Video.Streams[i].Done = true
			if d.Video.Streams[i].Size <= 0 {
				d.Video.Streams[i].Size = d.Downloaded()
			}
			d.Video.Step = i + 1
			d.Segments = nil
			d.Size = -1
			m.mu.Unlock()
			m.requestSave()
			files = append(files, streamPart(d, i))
		}
	}

	// Join (and cut, convert, add the extras).
	m.mu.Lock()
	d.Note = "Putting the picture and sound together…"
	if v.Audio != "" {
		d.Note = "Making the sound file…"
	}
	base := filepath.Join(d.Dir, strings.TrimSuffix(d.FileName, filepath.Ext(d.FileName)))
	m.mu.Unlock()
	out, note, err := tool.Finish(ctx, v, files, base+".join")
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &fatalError{"Could not make the final video file: " + err.Error()}
	}
	ext := filepath.Ext(out)
	m.mu.Lock()
	name := strings.TrimSuffix(d.FileName, filepath.Ext(d.FileName)) + ext
	target := filepath.Join(d.Dir, name)
	if exists(target) {
		target = filepath.Join(d.Dir, uniqueName(d.Dir, name, nil))
	}
	m.mu.Unlock()
	if err := renameRetry(out, target); err != nil {
		return &fatalError{"Could not give the video its name: " + err.Error()}
	}
	for _, f := range files { // the streams (or the live recording) are in the video now
		_ = os.Remove(f)
	}
	// The extras were saved next to the joined file's temporary name: rename them too.
	if matches, _ := filepath.Glob(base + ".join.*"); len(matches) > 0 {
		for _, x := range matches {
			_ = os.Rename(x, strings.TrimSuffix(target, ext)+strings.TrimPrefix(x, base+".join"))
		}
	}
	sum, err := hashFile(target)
	if err != nil {
		return &fatalError{"Could not read the finished video: " + err.Error()}
	}
	fi, _ := os.Stat(target)
	m.mu.Lock()
	for i := range d.Video.Streams {
		_ = os.Remove(streamPart(d, i))
	}
	_ = os.Remove(filepath.Join(d.Dir, d.FileName+partSuffix))
	d.FileName = filepath.Base(target)
	d.SavedAs = target
	d.SHA256 = sum
	if fi != nil {
		d.Size = fi.Size()
	}
	d.Segments = []Segment{{Start: 0, End: d.Size - 1, Done: d.Size}}
	d.Note = note
	d.Cookie = ""
	m.mu.Unlock()
	m.requestSave()
	return nil
}

// fetchWhole lets yt-dlp download a video that only comes in pieces. It
// starts again from the beginning after a pause (yt-dlp keeps no map of the
// pieces SwiftGet could use).
func (j *job) fetchWhole(v Video) (string, error) {
	m, d := j.m, j.d
	m.mu.Lock()
	ctx := j.ctx
	ext := ".mp4"
	if v.Audio != "" {
		ext = ".m4a"
	}
	out := filepath.Join(d.Dir, d.FileName+partSuffix+ext)
	d.Segments = []Segment{{Start: 0, End: -1}}
	d.Size = -1
	d.Resumable = false
	m.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", &fatalError{"Cannot create the folder: " + err.Error()}
	}
	_ = os.Remove(out)
	var last int64
	err := m.opt.Video.Fetch(ctx, v, out, func(done, total int64) {
		m.mu.Lock()
		if done > last {
			j.bytes.Add(done - last)
			last = done
		}
		end := int64(-1)
		if total > 0 {
			end = total - 1
			d.Size = total
		}
		d.Segments = []Segment{{Start: 0, End: end, Done: done}}
		m.mu.Unlock()
	})
	if err != nil {
		_ = os.Remove(out)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", &fatalError{"yt-dlp could not download this video: " + err.Error()}
	}
	return out, nil
}

func hostOfURL(raw string) string {
	i := strings.Index(raw, "://")
	if i < 0 {
		return ""
	}
	h := raw[i+3:]
	if k := strings.IndexAny(h, "/?#"); k >= 0 {
		h = h[:k]
	}
	if k := strings.LastIndex(h, ":"); k >= 0 && !strings.Contains(h[k:], "]") {
		h = h[:k]
	}
	return strings.ToLower(h)
}

// videoView shows a video as one file: sizes of all its streams together,
// the link of its page, and which stream is coming in now.
func videoView(d *Download, v *View) {
	vd := d.Video
	v.Video = true
	v.Live = vd.Live
	v.URL = vd.Page
	if u := hostOfURL(vd.Page); u != "" {
		v.Host = strings.TrimPrefix(u, "www.")
	}
	if vd.Live && d.SavedAs == "" { // a recording has no end size
		v.Size = -1
		v.Downloaded = d.Downloaded()
		return
	}
	if d.SavedAs != "" || len(vd.Streams) == 0 || vd.Whole {
		return
	}
	var total, got int64
	known := true
	for i, s := range vd.Streams {
		size := s.Size
		if i == vd.Step && d.Size > 0 {
			size = d.Size
		}
		if size <= 0 {
			known = false
		}
		total += size
		switch {
		case s.Done:
			got += size
		case i == vd.Step:
			got += d.Downloaded()
		}
	}
	v.Downloaded = got
	v.Size = -1
	if known {
		v.Size = total
	}
	if vd.Step < len(vd.Streams) && len(vd.Streams) > 1 {
		switch vd.Streams[vd.Step].Kind {
		case "video":
			v.Stream = "picture"
		case "audio":
			v.Stream = "sound"
		}
	}
}

// Fatal is an error that trying again will not fix (shown as it is).
func Fatal(msg string) error { return &fatalError{msg} }
