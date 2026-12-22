package engine

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"golang.org/x/time/rate"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type stopReason int

const (
	stopNone stopReason = iota
	stopPause
	stopRemove
	stopClose
	stopSchedule // the scheduled time is over: back to waiting
)

var errStalled = errors.New("no data came for a while, reconnecting")

// worker is one connection.
type worker struct {
	seg     int // index of the part it is filling, -1 = none
	bytes   atomic.Int64
	speed   float64 // guarded by Manager.mu
	retries int     // guarded by Manager.mu
	gotData bool    // guarded by Manager.mu: the site gives this connection data
}

// job is one download while it is running. Fields marked "mu" are guarded by
// Manager.mu.
type job struct {
	m        *Manager
	d        *Download
	ctx      context.Context    // mu
	cancel   context.CancelFunc // mu
	reason   stopReason         // mu
	file     *os.File           // mu (written once in prepare, read by workers)
	workers  []*worker          // mu
	bytes    atomic.Int64
	finished chan struct{}
	began    time.Time // when this run started (for the log)
	page     bool      // the link is a web page from the start, saved as one (set in prepare)

	conns   int
	scan    bool
	baseDir string
	folders map[string]string // remembered folder per type of file
	empty   bool              // the file is 0 bytes
	eofDone bool              // size was unknown and the server finished sending (mu)

	limit *rate.Limiter // this download's own speed limit

	// A live recording: closing recStop ends it properly (the file is kept).
	recStop chan struct{}
	recOnce sync.Once

	// A torrent's live numbers (mu).
	tmap           []byte
	peers, seeders int
}

func (m *Manager) startLocked(d *Download) {
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{
		m: m, d: d, ctx: ctx, cancel: cancel, finished: make(chan struct{}),
		conns: connsFor(m.settings, firstOf(d.Page, d.URL)), scan: m.settings.ScanFiles, baseDir: m.settings.DownloadDir,
		folders: m.settings.Folders, limit: NewLimiter(), recStop: make(chan struct{}),
	}
	setRate(j.limit, d.Limit)
	d.Status = StatusRunning
	d.Error = ""
	m.jobs[d.ID] = j
	j.began = time.Now()
	Logf("start #%s %s %q from %s (%s, %d connections)", d.ID, kindOf(d), d.FileName, firstOf(d.URL, d.Page), sizeLog(d.Size), j.conns)
	go j.run()
}

// stop asks the job to stop. Called with Manager.mu held.
func (j *job) stop(r stopReason) {
	if j.reason == stopNone || r == stopRemove || r == stopClose {
		j.reason = r
	}
	j.cancel()
}

func (j *job) run() {
	m, d := j.m, j.d
	var err error
	if d.Torrent != nil {
		err = j.runTorrent()
	} else if d.Video != nil {
		err = j.runVideo()
	} else {
		err = j.prepare()
		if err == nil {
			err = j.download()
		}
	}

	m.mu.Lock()
	stopped := err != nil && errors.Is(err, context.Canceled)
	complete := (err == nil || stopped) && (j.empty || j.eofDone || d.complete() || d.SavedAs != "")
	if d.Video != nil || d.Torrent != nil {
		complete = (err == nil || stopped) && d.SavedAs != "" // a video is complete only once joined
	}
	if complete && (j.reason == stopNone || j.reason == stopPause || j.reason == stopSchedule) {
		// Finished downloading, even if Pause came at the very last moment.
		if j.reason == stopPause || j.reason == stopSchedule {
			j.reason = stopNone
			j.ctx, j.cancel = context.WithCancel(context.Background())
		}
		d.Status = StatusChecking
		m.mu.Unlock()
		m.requestSave()
		err = j.finalize()
		m.mu.Lock()
	} else {
		f := j.file
		j.file = nil
		m.mu.Unlock()
		if f != nil {
			_ = f.Sync()
			_ = f.Close()
		}
		m.mu.Lock()
	}

	switch {
	case j.reason == stopRemove:
		// Remove() takes it off the list.
	case err == nil && d.Status == StatusDone:
		m.afterDoneLocked(d)
	case j.reason == stopClose:
		d.Status = StatusWaiting // starts again next time the app opens
	case j.reason == stopPause:
		d.Status = StatusPaused
	case j.reason == stopSchedule:
		d.Status = StatusWaiting
	case err != nil && m.relinkLocked(d, err):
		// Getting a fresh link from the file host's page.
	case err != nil:
		d.Status = StatusError
		d.Error = friendly(err)
	default:
		d.Status = StatusError
		d.Error = "The download stopped before it was complete. Press Resume."
	}
	j.logEnd(err)
	j.workers = nil
	m.today += j.bytes.Swap(0) // bytes since the last speed tick still count for "today"
	delete(m.jobs, d.ID)
	m.scheduleLocked()
	m.mu.Unlock()
	m.requestSave()
	close(j.finished)
}

// withRetry runs fn again after a growing wait when it fails with an error
// that retrying can fix.
func (j *job) withRetry(ctx context.Context, fn func() error) error {
	attempts := 0
	for {
		err := fn()
		if err == nil || ctx.Err() != nil || isFatal(err) {
			return err
		}
		attempts++
		if attempts > j.m.opt.MaxRetries {
			Logf("#%s gave up after %d tries: %v", j.d.ID, attempts, err)
			return err
		}
		Logf("#%s try %d failed, trying again in %s: %v", j.d.ID, attempts, j.backoff(attempts), err)
		if !sleepCtx(ctx, j.backoff(attempts)) {
			return ctx.Err()
		}
	}
}

func (j *job) backoff(attempt int) time.Duration {
	w := j.m.opt.RetryBase
	for i := 1; i < attempt && w < 30*time.Second; i++ {
		w *= 2
	}
	if w > 30*time.Second {
		w = 30 * time.Second
	}
	return w
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// sameFile reports whether the server still has the same file we started.
func sameFile(d *Download, info probeInfo) bool {
	if !info.Resumable || info.Size != d.Size {
		return false
	}
	if d.ETag != "" && info.ETag != "" && strings.TrimPrefix(d.ETag, "W/") != strings.TrimPrefix(info.ETag, "W/") {
		return false
	}
	if d.LastModified != "" && info.LastModified != "" && d.LastModified != info.LastModified {
		return false
	}
	return true
}

// prepare finds out about the file and opens the part file on disk. On a
// resume it checks the file on the server has not changed.
func (j *job) prepare() error {
	m, d := j.m, j.d
	m.mu.Lock()
	ctx := j.ctx
	savedAs := d.SavedAs
	hasProgress := len(d.Segments) > 0 && d.Downloaded() > 0
	m.mu.Unlock()

	if savedAs != "" {
		if exists(savedAs) {
			return nil // already saved, only the check is left
		}
		m.mu.Lock()
		d.SavedAs, d.SHA256, d.Segments = "", "", nil
		d.Note = "The finished file was missing, so it is downloading again."
		m.mu.Unlock()
		hasProgress = false
	}

	// Every byte is already here (the app closed during the last step):
	// no need to ask the server again.
	m.mu.Lock()
	allHere := hasProgress && d.complete()
	part0 := partPath(d)
	m.mu.Unlock()
	if allHere {
		if f, err := os.OpenFile(part0, os.O_RDWR, 0o644); err == nil {
			m.mu.Lock()
			j.file = f
			m.mu.Unlock()
			return nil
		}
	}

	m.mu.Lock()
	hdr := d.extra()
	m.mu.Unlock()
	var info probeInfo
	err := j.withRetry(ctx, func() error {
		var e error
		info, e = probe(ctx, m.client, d.URL, hdr)
		return e
	})
	if err != nil {
		return err
	}

	j.page = info.HTML
	if info.OwnName {
		m.mu.Lock()
		d.UserAgent = ownName // the parts are asked for in the same way
		m.mu.Unlock()
	}

	// A web page where a file was expected: a file host's page, not the file.
	if info.HTML {
		m.mu.Lock()
		name := strings.ToLower(d.NameHint + " " + d.URL)
		page := d.Page != ""
		m.mu.Unlock()
		if page || looksLikeFile(name) {
			return errNotFile
		}
	}

	if hasProgress {
		m.mu.Lock()
		same := d.Resumable && (sameFile(d, info) || (d.relinked && info.Resumable && info.Size == d.Size))
		d.relinked = false
		part := partPath(d)
		m.mu.Unlock()
		if same {
			f, err := os.OpenFile(part, os.O_RDWR, 0o644)
			if err == nil {
				if fi, err2 := f.Stat(); err2 == nil && fi.Size() == d.Size {
					m.mu.Lock()
					d.FinalURL = info.FinalURL
					j.file = f
					m.mu.Unlock()
					return nil
				}
				f.Close()
			}
			m.mu.Lock()
			d.Note = "The unfinished file was missing, so it started again from the beginning."
			m.mu.Unlock()
		} else {
			m.mu.Lock()
			if !d.Resumable || !info.Resumable {
				d.Note = "This site does not allow resuming, so it started again from the beginning."
			} else {
				d.Note = "The file changed on the server, so it started again from the beginning."
			}
			m.mu.Unlock()
		}
		_ = os.Remove(part)
	}

	// Fresh start.
	m.mu.Lock()
	d.FinalURL = info.FinalURL
	d.Size = info.Size
	d.Resumable = info.Resumable
	d.ETag = info.ETag
	d.LastModified = info.LastModified
	d.Segments = nil
	d.Retries = 0
	if d.FileName == "" {
		name := info.FileName
		if d.NameHint != "" {
			if n := cleanFileName(d.NameHint); n != "" {
				name = n // the browser's choice, e.g. from <a download="...">
			}
		}
		dir := d.Dir // a folder chosen for this download (Grab from page)
		if dir == "" {
			from := d.URL
			if d.Page != "" {
				from = d.Page // a game part: the file host's page is "the site"
			}
			dir = pickDir(m.settings, name, from)
		}
		taken := map[string]bool{}
		for _, o := range m.list {
			if o != d && o.FileName != "" && o.Dir != "" {
				taken[strings.ToLower(filepath.Join(o.Dir, o.FileName))] = true
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			m.mu.Unlock()
			return &fatalError{"Cannot create the folder " + dir + ": " + err.Error()}
		}
		d.Dir = dir
		d.FileName = uniqueName(dir, name, taken)
	}
	part := partPath(d)
	size := d.Size
	m.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		return &fatalError{"Cannot create the folder: " + err.Error()}
	}
	f, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return &fatalError{"Cannot create the file: " + err.Error()}
	}
	if size > 0 {
		// Reserve the space now: if the disk is too small we find out at once.
		if err := f.Truncate(size); err != nil {
			f.Close()
			_ = os.Remove(part)
			return &fatalError{fmt.Sprintf("Not enough free space on the disk for this file (%s). Free some space or choose another folder in Settings.", humanSize(size))}
		}
	}

	m.mu.Lock()
	j.file = f
	switch {
	case size == 0:
		j.empty = true
	case d.Resumable && size > 0:
		n := int64(j.conns)
		if maxParts := size / m.opt.MinSplit; maxParts < n {
			n = maxParts
		}
		if n < 1 {
			n = 1
		}
		per := size / n
		for i := int64(0); i < n; i++ {
			s := Segment{Start: i * per, End: (i+1)*per - 1}
			if i == n-1 {
				s.End = size - 1
			}
			d.Segments = append(d.Segments, s)
		}
	default:
		end := size - 1 // -1 stays -1 when the size is unknown
		if size < 0 {
			end = -1
		}
		d.Segments = []Segment{{Start: 0, End: end}}
	}
	m.mu.Unlock()
	m.requestSave()
	return nil
}

// restartMax: at most this much is thrown away to start again in one piece by
// itself. Someone with more on disk keeps it, and is told instead.
var restartMax int64 = 64 << 20

// download gets the whole file. Some sites (iLovePDF) say they can send
// parts, and then send the whole file for every part: that file is fetched
// again in one piece, over one connection, instead of failing.
func (j *job) download() error {
	err := j.downloadParts()
	if err == nil || !errors.Is(err, errNoResume) {
		return err
	}
	m, d := j.m, j.d
	m.mu.Lock()
	if !d.Resumable || d.Size <= 0 || d.Downloaded() > restartMax || j.ctx.Err() != nil {
		m.mu.Unlock()
		return err
	}
	d.Resumable = false
	d.Segments = []Segment{{Start: 0, End: d.Size - 1}}
	d.Note = "This site only sends the file in one piece, so one connection is used."
	m.mu.Unlock()
	Logf("#%s the site does not really send parts: getting the file in one piece", d.ID)
	m.requestSave()
	return j.downloadParts()
}

// downloadParts runs the connections until every part is on disk.
func (j *job) downloadParts() error {
	m, d := j.m, j.d
	m.mu.Lock()
	if j.empty || d.SavedAs != "" {
		m.mu.Unlock()
		return nil
	}
	ctx := j.ctx
	multi := d.Resumable && d.Size > 0
	n := 1
	if multi {
		n = j.conns
	}
	j.workers = make([]*worker, n)
	for i := range j.workers {
		j.workers[i] = &worker{seg: -1}
	}
	ws := j.workers
	m.mu.Unlock()

	workCtx, stopWork := context.WithCancel(ctx)
	defer stopWork()
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
	)
	for _, w := range ws {
		wg.Add(1)
		go func(w *worker) {
			defer wg.Done()
			for {
				idx := j.claim(w, multi)
				if idx < 0 {
					return
				}
				err := j.fillPart(workCtx, w, idx, multi)
				if err == errLeave {
					return // the others finish the file
				}
				if err != nil {
					errOnce.Do(func() { firstErr = err; stopWork() })
					return
				}
				if workCtx.Err() != nil {
					return
				}
			}
		}(w)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return firstErr
}

// claim gives a connection its next piece of work: first a part nobody is
// filling, otherwise it takes half of the biggest part another connection is
// still filling. This "smart splitting" keeps every connection busy until the
// very end. Returns -1 when there is nothing left worth doing.
func (j *job) claim(w *worker, multi bool) int {
	m, d := j.m, j.d
	m.mu.Lock()
	defer m.mu.Unlock()
	w.seg = -1
	if !multi {
		if len(d.Segments) == 1 && (d.Segments[0].End < 0 || d.Segments[0].Remaining() > 0) && !j.eofDone {
			w.seg = 0
			return 0
		}
		return -1
	}
	owned := map[int]bool{}
	for _, o := range j.workers {
		if o.seg >= 0 {
			owned[o.seg] = true
		}
	}
	for i, s := range d.Segments {
		if !owned[i] && s.Remaining() > 0 {
			w.seg = i
			return i
		}
	}
	best, bestRem := -1, int64(0)
	for i, s := range d.Segments {
		if owned[i] && s.Remaining() > bestRem {
			best, bestRem = i, s.Remaining()
		}
	}
	if best < 0 || bestRem < 2*m.opt.MinSplit {
		return -1
	}
	s := &d.Segments[best]
	buf := int64(m.opt.BufSize)
	// Leave room for the chunk the other connection may be writing right now.
	mid := s.Next() + buf + (bestRem-buf)/2
	ns := Segment{Start: mid, End: s.End}
	s.End = mid - 1
	d.Segments = append(d.Segments, ns)
	w.seg = len(d.Segments) - 1
	return w.seg
}

// fillPart downloads one part, reconnecting when the connection drops.
func (j *job) fillPart(ctx context.Context, w *worker, idx int, multi bool) error {
	m, d := j.m, j.d
	attempts := 0
	for {
		if ctx.Err() != nil {
			return nil
		}
		m.mu.Lock()
		s := d.Segments[idx]
		if s.End >= 0 && s.Remaining() <= 0 {
			m.mu.Unlock()
			return nil // this part is complete
		}
		if !multi && s.Done > 0 {
			// Without resume support a retry starts the file again.
			d.Segments[idx].Done = 0
			s.Done = 0
		}
		m.mu.Unlock()
		got, err := j.fetchOnce(ctx, w, idx, s.Next(), s.End, multi)
		if err == nil {
			m.mu.Lock()
			done := j.eofDone
			m.mu.Unlock()
			if done {
				return nil
			}
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if got > 0 {
			attempts = 0
		}
		// Many sites allow only a few connections and refuse the rest, while
		// the file itself is fine: the refused one leaves, the others go on.
		refused := multi && got == 0 && tooMany(err)
		if refused && attempts >= 2 && j.leave(w) {
			Logf("#%s the site refuses connection %d (%v): going on with fewer", d.ID, idx+1, err)
			return errLeave
		}
		if isFatal(err) && !(refused && attempts < 3 && j.othersAtWork(w)) {
			return err
		}
		attempts++
		m.mu.Lock()
		w.retries++
		d.Retries++
		m.mu.Unlock()
		if attempts > m.opt.MaxRetries {
			if multi && j.leave(w) {
				Logf("#%s connection %d keeps failing (%v): going on with fewer", d.ID, idx+1, err)
				return errLeave
			}
			Logf("#%s connection %d gave up after %d tries: %v", d.ID, idx+1, attempts, err)
			return err
		}
		if attempts == 1 {
			Logf("#%s connection %d dropped, reconnecting: %v", d.ID, idx+1, err)
		}
		if !sleepCtx(ctx, j.backoff(attempts)) {
			return nil
		}
	}
}

// errLeave: this connection stops, the others finish the file.
var errLeave = errors.New("this connection is not needed")

// tooMany: an answer sites give to the connections they do not want.
func tooMany(err error) bool {
	var he *httpError
	return errors.As(err, &he) && (he.Code == 403 || he.Code == 429 || he.Code == 503 || he.Code == 509)
}

// othersAtWork: another connection is on a part now.
func (j *job) othersAtWork(w *worker) bool {
	j.m.mu.Lock()
	defer j.m.mu.Unlock()
	for _, o := range j.workers {
		if o != w && o.seg >= 0 {
			return true
		}
	}
	return false
}

// leave gives w's part back, but only while another connection that really
// gets data is there to finish it. The last one never leaves.
func (j *job) leave(w *worker) bool {
	j.m.mu.Lock()
	defer j.m.mu.Unlock()
	for _, o := range j.workers {
		if o != w && o.seg >= 0 && o.gotData {
			w.seg = -1
			return true
		}
	}
	return false
}

// fetchOnce makes one request and writes what arrives into the part file.
func (j *job) fetchOnce(ctx context.Context, w *worker, idx int, pos, end int64, ranged bool) (int64, error) {
	m, d := j.m, j.d
	rctx, rcancel := context.WithCancel(ctx)
	defer rcancel()
	stall := time.AfterFunc(m.opt.StallTimeout, rcancel)
	defer stall.Stop()

	m.mu.Lock()
	hdr := d.extra()
	m.mu.Unlock()
	req, err := newRequest(rctx, d.URL, hdr)
	if err != nil {
		return 0, &fatalError{"This link is not valid: " + err.Error()}
	}
	if ranged {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", pos, end))
	}
	resp, err := m.client.Do(req)
	if err != nil {
		if ctx.Err() == nil && rctx.Err() != nil {
			return 0, errStalled
		}
		return 0, err
	}
	defer resp.Body.Close()
	if ranged {
		if resp.StatusCode == 200 {
			// A web page instead (the link ran out, or a sign-in is needed):
			// what is on disk stays.
			if isWebPage(resp.Header) && !j.page {
				return 0, errNotFile
			}
			// The whole file instead of the part: fine for the part that begins
			// at the first byte (we stop reading where it ends).
			m.mu.Lock()
			size := d.Size
			m.mu.Unlock()
			if pos != 0 || packed(resp) || (resp.ContentLength >= 0 && resp.ContentLength != size) {
				return 0, errNoResume
			}
		} else if resp.StatusCode != 206 {
			return 0, &httpError{Code: resp.StatusCode}
		} else if st, _, _, ok := parseContentRange(resp.Header.Get("Content-Range")); !ok || st != pos {
			return 0, errNoResume
		}
	} else if resp.StatusCode != 200 {
		return 0, &httpError{Code: resp.StatusCode}
	} else {
		// The whole file, but is it still the one we asked about?
		if isWebPage(resp.Header) && !j.page {
			return 0, errNotFile
		}
		if end >= 0 && resp.ContentLength >= 0 && resp.ContentLength != end+1 {
			return 0, &fatalError{"The file changed on the server while it was downloading. Remove it and add the link again."}
		}
	}

	body := io.Reader(resp.Body)
	if packed(resp) && !ranged {
		// Sent packed though we asked for it as it is: unpack it, like a browser.
		z, err := gzip.NewReader(resp.Body)
		if err != nil {
			return 0, err
		}
		body = z
	}

	f := j.file
	buf := make([]byte, m.opt.BufSize)
	var got int64
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			stall.Reset(m.opt.StallTimeout)
			m.mu.Lock()
			s := d.Segments[idx]
			cur := s.Next()
			allowed := int64(n)
			if s.End >= 0 {
				left := s.End - cur + 1
				if left <= 0 {
					m.mu.Unlock()
					return got, nil
				}
				if allowed > left {
					allowed = left
				}
			}
			m.mu.Unlock()
			if _, werr := f.WriteAt(buf[:allowed], cur); werr != nil {
				return got, &fatalError{"Could not write to the disk: " + werr.Error()}
			}
			m.mu.Lock()
			d.Segments[idx].Done += allowed
			w.gotData = true
			m.mu.Unlock()
			w.bytes.Add(allowed)
			j.bytes.Add(allowed)
			got += allowed
			if err := j.throttle(int(allowed)); err != nil {
				return got, err
			}
			if allowed < int64(n) {
				return got, nil // another connection took over the rest
			}
		}
		if rerr == io.EOF {
			m.mu.Lock()
			s := d.Segments[idx]
			if s.End < 0 {
				// Size was unknown: the server says this is the end.
				d.Segments[idx].End = s.Start + s.Done - 1
				d.Size = s.Done
				j.eofDone = true
				m.mu.Unlock()
				return got, nil
			}
			m.mu.Unlock()
			if s.Remaining() > 0 {
				return got, errShort
			}
			return got, nil
		}
		if rerr != nil {
			if ctx.Err() == nil && rctx.Err() != nil {
				return got, errStalled
			}
			return got, rerr
		}
	}
}

// finalize checks the finished file, gives it its real name and scans it.
func (j *job) finalize() error {
	m, d := j.m, j.d
	m.mu.Lock()
	f := j.file
	j.file = nil
	ctx := j.ctx
	savedAs := d.SavedAs
	part := partPath(d)
	size := d.Size
	m.mu.Unlock()
	if f != nil {
		_ = f.Sync()
		_ = f.Close()
	}

	if savedAs == "" {
		fi, err := os.Stat(part)
		if err != nil {
			return &fatalError{"The downloaded file disappeared before it was finished: " + err.Error()}
		}
		if size >= 0 && fi.Size() != size {
			m.mu.Lock()
			d.Segments = nil
			m.mu.Unlock()
			return &fatalError{"The finished file had the wrong size, so it was thrown away. Press Resume to download it again."}
		}
		sum, err := hashFile(part)
		if err != nil {
			return &fatalError{"Could not read the finished file: " + err.Error()}
		}
		m.mu.Lock()
		target := filepath.Join(d.Dir, d.FileName)
		if exists(target) {
			target = filepath.Join(d.Dir, uniqueName(d.Dir, d.FileName, nil))
		}
		m.mu.Unlock()
		if err := renameRetry(part, target); err != nil {
			return &fatalError{"Could not give the file its name: " + err.Error()}
		}
		m.mu.Lock()
		d.SavedAs = target
		d.FileName = filepath.Base(target)
		d.SHA256 = sum
		d.Risky = riskyOf(d)
		savedAs = target
		m.mu.Unlock()
		m.requestSave()
	}

	res, detail := ScanOff, "Virus scan is switched off in Settings."
	if j.scan {
		res, detail = m.opt.Scanner(ctx, savedAs)
	}
	if ctx.Err() != nil {
		return ctx.Err() // closing: the scan runs again next time
	}
	m.mu.Lock()
	d.Scan, d.ScanDetail = res, detail
	d.Risky = riskyOf(d)
	d.Status = StatusDone
	d.Finished = time.Now()
	d.Cookie = "" // not needed any more; do not keep login cookies on disk
	m.mu.Unlock()
	return nil
}

// riskyOf: the file can run code when opened (for a torrent: any ticked file can).
func riskyOf(d *Download) bool {
	if d.Torrent != nil {
		for _, f := range d.Torrent.Files {
			if f.Want && isRisky(f.Path) {
				return true
			}
		}
		return false
	}
	return isRisky(d.FileName)
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, 1<<20)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// renameRetry renames, trying again for a few seconds: on Windows an
// antivirus often holds a fresh file open for a moment.
func renameRetry(from, to string) error {
	var err error
	for i := 0; i < 25; i++ {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

func humanSize(n int64) string {
	const k = 1024.0
	f := float64(n)
	switch {
	case f >= k*k*k:
		return fmt.Sprintf("%.1f GB", f/(k*k*k))
	case f >= k*k:
		return fmt.Sprintf("%.1f MB", f/(k*k))
	case f >= k:
		return fmt.Sprintf("%.0f KB", f/k)
	}
	return fmt.Sprintf("%d bytes", n)
}
