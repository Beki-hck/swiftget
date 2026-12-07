package engine

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// Speed limits and the schedule.
//
// One speed limit is shared by every download (torrents too: package bt is
// given the same limiter), and each download can have its own on top. The
// schedule lets downloads run only between two times of the day; outside it
// they wait.

// NewLimiter is the shared speed limiter (no limit until Settings say so).
// Its burst is set (1 MB): the torrent library fills in a zero burst itself,
// and with no limit its sum overflows to a negative number, which stops
// torrents from getting their list of files.
func NewLimiter() *rate.Limiter { return rate.NewLimiter(rate.Inf, 1<<20) }

// setRate changes a limiter to bytesPerSec (0 = no limit).
func setRate(l *rate.Limiter, bytesPerSec int64) {
	if bytesPerSec <= 0 {
		l.SetLimit(rate.Inf)
		l.SetBurst(1 << 20)
		return
	}
	burst := int(bytesPerSec / 4)
	if burst < 64<<10 {
		burst = 64 << 10
	}
	l.SetBurst(burst)
	l.SetLimit(rate.Limit(bytesPerSec))
}

// waitN waits until n bytes may be taken (in pieces no bigger than the burst).
func waitN(ctx context.Context, l *rate.Limiter, n int) error {
	if l == nil || l.Limit() == rate.Inf {
		return nil
	}
	for n > 0 {
		k := n
		if b := l.Burst(); b > 0 && k > b {
			k = b
		}
		if err := l.WaitN(ctx, k); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return nil // limit changed meanwhile: carry on
		}
		n -= k
	}
	return nil
}

// throttle is called by a connection after it got n bytes.
func (j *job) throttle(n int) error {
	if err := waitN(j.ctx, j.m.limiter, n); err != nil {
		return err
	}
	return waitN(j.ctx, j.limit, n)
}

// SetLimit gives one download its own speed limit (bytes a second, 0 = none).
func (m *Manager) SetLimit(id string, bytesPerSec int64) {
	if bytesPerSec < 0 {
		bytesPerSec = 0
	}
	m.mu.Lock()
	if d := m.find(id); d != nil {
		d.Limit = bytesPerSec
		if j := m.jobs[id]; j != nil {
			setRate(j.limit, bytesPerSec)
		}
	}
	m.mu.Unlock()
	m.requestSave()
}

// ---------- schedule ----------

// clock reads "HH:MM" as minutes after midnight.
func clock(s string) (int, bool) {
	h, mm, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, false
	}
	a, err1 := strconv.Atoi(h)
	b, err2 := strconv.Atoi(mm)
	if err1 != nil || err2 != nil || a < 0 || a > 23 || b < 0 || b > 59 {
		return 0, false
	}
	return a*60 + b, true
}

// ValidClock says whether s is a time like "01:30".
func ValidClock(s string) bool { _, ok := clock(s); return ok }

// scheduleOpen says whether downloads may run now.
func scheduleOpen(s Settings, now time.Time) bool {
	if !s.ScheduleOn {
		return true
	}
	from, ok1 := clock(s.ScheduleFrom)
	to, ok2 := clock(s.ScheduleTo)
	if !ok1 || !ok2 || from == to {
		return true
	}
	t := now.Hour()*60 + now.Minute()
	if from < to {
		return t >= from && t < to
	}
	return t >= from || t < to // over midnight, like 23:00 to 07:00
}

func scheduleNote(s Settings) string {
	return fmt.Sprintf("Waiting for the time you set: downloads run from %s to %s. Change it in Settings.", s.ScheduleFrom, s.ScheduleTo)
}

// checkScheduleLocked stops running downloads when the time is over, and
// starts waiting ones when it begins. Called every tick.
func (m *Manager) checkScheduleLocked(now time.Time) {
	open := scheduleOpen(m.settings, now)
	if open == m.schedOpen {
		return
	}
	m.schedOpen = open
	if !open {
		for _, j := range m.jobs {
			j.stop(stopSchedule)
		}
	}
	m.scheduleLocked()
}

// holdWords starts every note of a hold, so it can be taken away after.
const holdWords = "Waiting while "

// SetHold makes every download wait (running ones stop, nothing is lost),
// for example while a full-screen game runs; why = "a full-screen game or film
// runs". "" lets them go on.
func (m *Manager) SetHold(why string) {
	note := ""
	if why != "" {
		note = holdWords + why + "."
	}
	m.mu.Lock()
	if note == m.hold {
		m.mu.Unlock()
		return
	}
	m.hold = note
	if note != "" {
		for _, j := range m.jobs {
			j.stop(stopSchedule)
		}
	}
	m.scheduleLocked()
	m.mu.Unlock()
	m.requestSave()
}

// ---------- speed modes ----------

// Speed modes, measured against the best speed seen on this line.
const (
	ModeFull   = ""
	ModeBrowse = "browse" // leave room for browsing: about 60%
	ModeSlow   = "slow"   // about 25%
)

// guessPeak is used until a real speed was seen (1 MB/s).
const guessPeak = 1 << 20

// effectiveLimit is the limit for all downloads together now (0 = none).
func effectiveLimit(s Settings) int64 {
	peak := s.LinePeak
	if peak <= 0 {
		peak = guessPeak
	}
	var mode int64
	switch s.SpeedMode {
	case ModeBrowse:
		mode = max(peak*6/10, 64<<10)
	case ModeSlow:
		mode = max(peak/4, 32<<10)
	}
	switch {
	case mode == 0:
		return s.SpeedLimit
	case s.SpeedLimit > 0 && s.SpeedLimit < mode:
		return s.SpeedLimit
	}
	return mode
}

// learnPeakLocked remembers the best speed seen (only at full speed; written
// to the settings file when SwiftGet closes or settings are saved).
func (m *Manager) learnPeakLocked(total float64) {
	if m.settings.SpeedMode != ModeFull || m.settings.SpeedLimit > 0 && total >= float64(m.settings.SpeedLimit)*0.9 {
		return
	}
	t := int64(total)
	if t <= m.settings.LinePeak*11/10 || t < 16<<10 {
		return
	}
	m.settings.LinePeak = t
}

// SetSpeedMode chooses full speed, "browse" or "slow" (the buttons under the speed).
func (m *Manager) SetSpeedMode(mode string) error {
	if mode != ModeFull && mode != ModeBrowse && mode != ModeSlow {
		return errors.New("unknown speed mode")
	}
	m.mu.Lock()
	m.settings.SpeedMode = mode
	s := m.settings
	setRate(m.limiter, effectiveLimit(s))
	m.mu.Unlock()
	return m.saveSettings(s)
}
