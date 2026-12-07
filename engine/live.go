package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Live streams: recorded with ffmpeg from now until the person clicks
// "Stop recording" (or the minutes they set run out). The recording is kept
// as MPEG-TS while it runs (it plays even if cut off), then made into an MP4.

// LiveRecorder is what the engine needs to record a live stream (package video).
type LiveRecorder interface {
	Record(ctx context.Context, v Video, links []VideoLink, out string, stop <-chan struct{}, progress func(size int64, secs float64)) error
}

// liveOut is where a live recording is kept while it runs.
func liveOut(d *Download) string { return filepath.Join(d.Dir, d.FileName+".live"+partSuffix) }

// LiveClock writes seconds as 1:02:03 or 2:03.
func LiveClock(secs float64) string {
	s := int(secs)
	if s < 3600 {
		return fmt.Sprintf("%d:%02d", s/60, s%60)
	}
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// stopRecording ends a live recording properly (the file is kept and made into a video).
func (j *job) stopRecording() {
	j.recOnce.Do(func() {
		if j.recStop != nil {
			close(j.recStop)
		}
	})
}

// recordLive records the stream; it returns the recorded file.
func (j *job) recordLive(v Video, links []VideoLink) (string, error) {
	m, d := j.m, j.d
	rec, ok := m.opt.Video.(LiveRecorder)
	if !ok {
		return "", &fatalError{"This copy of SwiftGet cannot record live streams."}
	}
	m.mu.Lock()
	ctx := j.ctx
	out := liveOut(d)
	if d.Video.Recorded {
		// SwiftGet was closed while recording: save what was recorded then.
		if fi, err := os.Stat(out); err == nil && fi.Size() > 0 {
			m.mu.Unlock()
			return out, nil
		}
	}
	d.Video.Recorded = true
	d.Video.Started = time.Now()
	d.Size = -1
	d.Resumable = false
	d.Segments = []Segment{{Start: 0, End: -1}}
	d.Note = "Recording live…"
	m.mu.Unlock()
	m.requestSave()
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", &fatalError{"Cannot create the folder: " + err.Error()}
	}
	_ = os.Remove(out)
	minute := m.opt.Minute
	if minute <= 0 {
		minute = time.Minute
	}
	if v.Minutes > 0 {
		t := time.AfterFunc(time.Duration(v.Minutes)*minute, j.stopRecording)
		defer t.Stop()
	}
	var last int64
	err := rec.Record(ctx, v, links, out, j.recStop, func(size int64, secs float64) {
		m.mu.Lock()
		if size > last {
			j.bytes.Add(size - last)
			last = size
		}
		d.Segments = []Segment{{Start: 0, End: -1, Done: size}}
		select {
		case <-j.recStop:
			d.Note = "Finishing the recording…"
		default:
			d.Note = "Recording live · " + LiveClock(secs)
		}
		m.mu.Unlock()
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err() // SwiftGet is closing: the recording so far is kept for next time
		}
		_ = os.Remove(out)
		m.mu.Lock()
		d.Video.Recorded = false
		m.mu.Unlock()
		return "", &fatalError{err.Error()}
	}
	m.mu.Lock()
	d.Note = "Making the video file…"
	m.mu.Unlock()
	return out, nil
}
