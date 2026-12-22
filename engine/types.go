// Package engine is SwiftGet's download engine: it splits a file into parts,
// downloads the parts at the same time over separate connections, saves its
// progress every second, retries when the connection drops, and checks the
// finished file.
package engine

import (
	"path/filepath"
	"strings"
	"time"
)

// Status is where a download is in its life.
type Status string

const (
	StatusAsking   Status = "asking"   // new: waits for the user to choose where to save it
	StatusLink     Status = "link"     // waits for its real file link from a file host's page (gone through in Chrome)
	StatusWaiting  Status = "waiting"  // in the queue, starts when a slot is free
	StatusRunning  Status = "running"  // downloading now
	StatusPaused   Status = "paused"   // stopped by the user, can resume
	StatusChecking Status = "checking" // finished downloading, being checked
	StatusDone     Status = "done"     // finished and saved
	StatusError    Status = "error"    // stopped because of a problem (see Error)
)

// Scan results.
const (
	ScanSafe       = "safe"
	ScanThreat     = "threat"
	ScanNotScanned = "not-scanned"
	ScanOff        = "off"
)

// Segment is one part of the file. End is inclusive; -1 means "size unknown,
// read until the server stops". Done is how many bytes of this part are on disk.
type Segment struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
	Done  int64 `json:"done"`
}

// Next is the first byte of this part that is not on disk yet.
func (s Segment) Next() int64 { return s.Start + s.Done }

// Remaining is how many bytes of this part are still missing (-1 if unknown).
func (s Segment) Remaining() int64 {
	if s.End < 0 {
		return -1
	}
	return s.End - s.Start + 1 - s.Done
}

// Download is everything SwiftGet remembers about one download. It is saved to
// disk, so it survives a crash or a restart.
type Download struct {
	ID           string    `json:"id"`
	URL          string    `json:"url"`
	FinalURL     string    `json:"finalUrl,omitempty"`
	FileName     string    `json:"fileName"`
	Dir          string    `json:"dir"`
	Size         int64     `json:"size"` // -1 = unknown
	Resumable    bool      `json:"resumable"`
	ETag         string    `json:"etag,omitempty"`
	LastModified string    `json:"lastModified,omitempty"`
	Segments     []Segment `json:"segments,omitempty"`
	Status       Status    `json:"status"`
	Error        string    `json:"error,omitempty"`
	Note         string    `json:"note,omitempty"`
	Limit        int64     `json:"limit,omitempty"` // this download's own speed limit, bytes a second (0 = none)
	Added        time.Time `json:"added"`
	Finished     time.Time `json:"finished,omitempty"`
	SavedAs      string    `json:"savedAs,omitempty"` // full path of the finished file
	SHA256       string    `json:"sha256,omitempty"`
	Scan         string    `json:"scan,omitempty"`
	ScanDetail   string    `json:"scanDetail,omitempty"`
	Risky        bool      `json:"risky,omitempty"`
	Retries      int       `json:"retries,omitempty"`

	// Sent by the browser extension, so sites that need a login or check
	// where you came from still give the file.
	Referer     string `json:"referer,omitempty"`
	Cookie      string `json:"cookie,omitempty"` // only sent to CookieHost; cleared when done
	CookieHost  string `json:"cookieHost,omitempty"`
	UserAgent   string `json:"userAgent,omitempty"`
	NameHint    string `json:"nameHint,omitempty"` // the name the browser chose
	FromBrowser bool   `json:"fromBrowser,omitempty"`
	// From is the page in front in Chrome when the download was clicked (Referer
	// is often only the site's front page). Refresh link opens it again.
	From string `json:"from,omitempty"`

	// Suggested is the name the server gave, found while the user chooses
	// where to save the file.
	Suggested string `json:"suggested,omitempty"`

	// Page is a file host's page (like datanodes.to/abc/file.rar) that gives
	// the real link after a wait and a button. Linked: URL is that real link.
	// Relinks counts fresh links fetched after one ran out.
	Page     string    `json:"page,omitempty"`
	Linked   bool      `json:"linked,omitempty"`
	Relinks  int       `json:"relinks,omitempty"`
	Mirrors  []string  `json:"mirrors,omitempty"`  // other hosts' pages for the same file, not tried yet
	Set      string    `json:"set,omitempty"`      // the group it belongs to (e.g. a game's parts)
	Next     time.Time `json:"next,omitempty"`     // "Download next": starts before the others waiting
	Unpacked string    `json:"unpacked,omitempty"` // the folder it was unpacked into
	// OpenWhenDone: open the file with its usual program when it is done (right-click menu).
	OpenWhenDone bool `json:"openWhenDone,omitempty"`

	// Video: a video from YouTube or another site (see video.go).
	Video *Video `json:"video,omitempty"`

	// Torrent: a torrent (see torrent.go). URL is then its magnet link.
	Torrent *Torrent `json:"torrent,omitempty"`

	resolving bool      // its page is open in Chrome right now (not saved)
	relinked  bool      // a fresh link for a file already partly downloaded (not saved)
	linkAfter time.Time // do not open its page again before this (not saved)
}

// AddOptions describe a new download. Only URL is required; the rest comes
// from the browser extension.
type AddOptions struct {
	URL       string `json:"url"`
	Referer   string `json:"referrer"`
	Cookie    string `json:"cookie"`
	UserAgent string `json:"userAgent"`
	FileName  string `json:"fileName"`
	From      string `json:"from"` // the page it was clicked on (never sent to a site)

	// Ask holds the download until the user chooses where to save it (only if
	// "Ask where to save" is on in Settings). Never set by the browser itself.
	Ask bool `json:"-"`

	// Dir saves the file in this folder instead of the usual one for its type
	// (used by "Grab from page"). Never set by the browser itself.
	Dir string `json:"-"`

	// HostPage: URL is a file host's page; the download waits (status
	// "link") until the page is gone through in Chrome. Set names its group.
	HostPage bool   `json:"-"`
	Set      string `json:"-"`
	// Mirrors: the same file on other file hosts' pages, tried in turn when
	// this host has lost it (removed, premium only, its link keeps failing).
	Mirrors []string `json:"-"`

	// Video: URL is a video's page; yt-dlp finds the streams. FileName is
	// then the name to give the finished video. Never set by the browser itself.
	Video *Video `json:"-"`

	// Torrent: a torrent whose list of files the TorrentTool already has (URL
	// is ignored). Dir is the folder its folder goes in ("" = the usual one).
	Torrent *Torrent `json:"-"`
}

// extra is what a request for this download adds to the usual headers.
func (d *Download) extra() extraHeaders {
	return extraHeaders{Referer: d.Referer, Cookie: d.Cookie, CookieHost: d.CookieHost, UserAgent: d.UserAgent}
}

// copy is a copy that shares nothing the download goes on changing (its
// parts and video details), so it can be read without the lock.
func (d *Download) copy() Download {
	c := *d
	c.Segments = append([]Segment(nil), d.Segments...)
	if d.Video != nil {
		v := *d.Video
		v.Streams = append([]VStream(nil), d.Video.Streams...)
		c.Video = &v
	}
	if d.Torrent != nil {
		t := *d.Torrent
		t.Files = append([]TFile(nil), d.Torrent.Files...)
		c.Torrent = &t
	}
	return c
}

// Downloaded is the number of bytes on disk.
func (d *Download) Downloaded() int64 {
	var n int64
	for _, s := range d.Segments {
		n += s.Done
	}
	return n
}

// complete reports whether every part is fully on disk.
func (d *Download) complete() bool {
	if len(d.Segments) == 0 {
		return false
	}
	for _, s := range d.Segments {
		if s.End < 0 || s.Remaining() != 0 {
			return false
		}
	}
	return true
}

// Settings the user can change.
type Settings struct {
	DownloadDir string `json:"downloadDir"` // base folder; files go into a sub-folder per type
	Connections int    `json:"connections"` // connections per file, 1..32
	MaxActive   int    `json:"maxActive"`   // downloads at the same time, 1..10
	ScanFiles   bool   `json:"scanFiles"`   // scan finished files with Windows Defender
	AskWhere    bool   `json:"askWhere"`    // ask where to save each new download
	// VideoQuality is the remembered video quality ("1080", "720", "best",
	// "mp3", "m4a"); "" = show the video box each time.
	VideoQuality string `json:"videoQuality,omitempty"`

	// Folders are the remembered folders per type of file (Category name ->
	// full folder path). A type not listed goes to DownloadDir\<Category>.
	Folders map[string]string `json:"folders"`

	// SpeedLimit is the most all downloads together may use, in bytes a
	// second (0 = no limit).
	SpeedLimit int64 `json:"speedLimit,omitempty"`
	// SpeedMode: "" = full speed, "browse" = leave room for browsing, "slow".
	SpeedMode string `json:"speedMode,omitempty"`
	// LinePeak: the best speed seen (bytes a second), what the modes are measured against.
	LinePeak int64 `json:"linePeak,omitempty"`
	// Passwords to try on packed files (one per line in Settings).
	Passwords []string `json:"passwords,omitempty"`
	// DoneSound: a short sound when a download (or a whole group) is done.
	DoneSound bool `json:"doneSound,omitempty"`
	// WatchFolder: .torrent files put here start by themselves ("" = off).
	WatchFolder string `json:"watchFolder,omitempty"`
	// PhoneMinutes: how long a phone link works (0 = 30).
	PhoneMinutes int `json:"phoneMinutes,omitempty"`
	// The schedule: downloads run only from ScheduleFrom to ScheduleTo
	// ("01:00", "07:00"; over midnight is fine) when ScheduleOn.
	ScheduleOn   bool   `json:"scheduleOn,omitempty"`
	ScheduleFrom string `json:"scheduleFrom,omitempty"`
	ScheduleTo   string `json:"scheduleTo,omitempty"`
	// WatchClipboard: a download link copied anywhere is offered in the window.
	WatchClipboard bool `json:"watchClipboard,omitempty"`
	// Welcomed: the first-start guide was shown (and closed).
	Welcomed bool `json:"welcomed,omitempty"`
	// CloseToTray: old setting, no longer used (it was off by default).
	CloseToTray bool `json:"closeToTray,omitempty"`
	// QuitOnClose: closing the window quits SwiftGet. Off by default: closing keeps it
	// running by the clock so downloads carry on (user request, 7 Dec: "when I close with X
	// downloading won't resume").
	QuitOnClose bool `json:"quitOnClose,omitempty"`
	// KeepOnFullScreen: keep downloading while a full-screen game or film runs
	// (normally downloads wait then, so the game or film gets the line).
	KeepOnFullScreen bool `json:"keepOnFullScreen,omitempty"`
	// DoneMessage: a Windows message by the clock when a download (or a whole group) is done.
	DoneMessage bool `json:"doneMessage,omitempty"`
	// NoMeter: old setting, no longer used (the meter is now off unless ShowMeter).
	NoMeter bool `json:"noMeter,omitempty"`
	// ShowMeter: show the small always-on-top speed meter (user request, 5 Dec: off by default,
	// "I don't want to see this on every screen").
	ShowMeter bool `json:"showMeter,omitempty"`
	// NoAutoChrome: do NOT start Chrome by itself (without a window) when game parts wait
	// for it (user request, 7 Dec: parts stalled while Chrome was closed and he was away).
	NoAutoChrome bool `json:"noAutoChrome,omitempty"`
	// NoUpdateCheck: do not look for a newer SwiftGet once a day (it is only offered, never installed by itself).
	NoUpdateCheck bool `json:"noUpdateCheck,omitempty"`
	// MeterX/MeterY: where the speed meter was left (0,0 = bottom right).
	MeterX int `json:"meterX,omitempty"`
	MeterY int `json:"meterY,omitempty"`

	// Sites are options for one site: its own number of connections, its own folder.
	Sites []SiteRule `json:"sites,omitempty"`
	// Rules send files whose name holds some words to a folder.
	Rules []FolderRule `json:"rules,omitempty"`
	// TVShows puts episodes ("Show.Name.S01E02...") in <DownloadDir>/TV Shows/<Show Name>.
	TVShows bool `json:"tvShows,omitempty"`
	// Unzip unpacks finished .zip / .7z / .rar files into a folder next to them.
	Unzip bool `json:"unzip,omitempty"`
}

// SiteRule is what is chosen for one site (and its sub-sites).
type SiteRule struct {
	Host        string `json:"host"`        // "example.com"
	Connections int    `json:"connections"` // 0 = the usual number
	Folder      string `json:"folder"`      // "" = the usual folder
}

// FolderRule: a file whose name holds Contains (any case) goes to Folder.
type FolderRule struct {
	Contains string `json:"contains"`
	Folder   string `json:"folder"`
}

func (s *Settings) normalize() {
	if s.PhoneMinutes < 0 || s.PhoneMinutes > 24*60 {
		s.PhoneMinutes = 0
	}
	var pw []string
	for _, p := range s.Passwords {
		if p = strings.TrimSpace(p); p != "" && len(pw) < 200 {
			pw = append(pw, p)
		}
	}
	s.Passwords = pw
	if s.SpeedMode != ModeBrowse && s.SpeedMode != ModeSlow {
		s.SpeedMode = ModeFull
	}
	if s.Connections < 1 {
		s.Connections = 8
	}
	if s.Connections > 32 {
		s.Connections = 32
	}
	if s.MaxActive < 1 {
		s.MaxActive = 3
	}
	if s.MaxActive > 10 {
		s.MaxActive = 10
	}
	switch s.VideoQuality {
	case "", "best", "mp3", "m4a", "4320", "2160", "1440", "1080", "720", "480", "360", "240", "144":
	default:
		s.VideoQuality = ""
	}
	clean := map[string]string{}
	for cat, dir := range s.Folders {
		dir = strings.TrimSpace(dir)
		if isCategory(cat) && filepath.IsAbs(dir) {
			clean[cat] = filepath.Clean(dir)
		}
	}
	s.Folders = clean
}

// WorkerView describes one live connection, for the details panel.
type WorkerView struct {
	N       int     `json:"n"`
	Speed   float64 `json:"speed"`
	From    int64   `json:"from"`
	To      int64   `json:"to"`
	Retries int     `json:"retries"`
}

// View is what the window shows for one download.
type View struct {
	ID           string       `json:"id"`
	URL          string       `json:"url"`
	FileName     string       `json:"fileName"`
	Dir          string       `json:"dir"`
	SavedAs      string       `json:"savedAs"`
	Host         string       `json:"host"`
	Category     string       `json:"category"`
	Size         int64        `json:"size"`
	Downloaded   int64        `json:"downloaded"`
	Speed        float64      `json:"speed"`
	ETA          int64        `json:"eta"` // seconds, -1 = unknown
	Status       Status       `json:"status"`
	Error        string       `json:"error"`
	Note         string       `json:"note"`
	Limit        int64        `json:"limit"` // its own speed limit (0 = none)
	Resumable    bool         `json:"resumable"`
	Map          []byte       `json:"map"` // 160 cells: 0 still to get, 1 filling now, 2 done
	Workers      []WorkerView `json:"workers"`
	SHA256       string       `json:"sha256"`
	Scan         string       `json:"scan"`
	ScanDetail   string       `json:"scanDetail"`
	Risky        bool         `json:"risky"`
	Retries      int          `json:"retries"`
	Added        time.Time    `json:"added"`
	Finished     time.Time    `json:"finished"`
	FromBrowser  bool         `json:"fromBrowser"`
	Page         string       `json:"page"`
	Set          string       `json:"set"`
	Unpacked     string       `json:"unpacked"`
	OpenWhenDone bool         `json:"openWhenDone"`
	Video        bool         `json:"video"`
	Live         bool         `json:"live"`   // a live stream being recorded ("Stop recording" ends it)
	Stream       string       `json:"stream"` // for a video: which stream is downloading ("picture", "sound")
	Torrent      *TorrentView `json:"torrent,omitempty"`
}

// Snapshot is the whole picture the window draws, sent twice a second.
type Snapshot struct {
	Downloads  []View    `json:"downloads"`
	TotalSpeed float64   `json:"totalSpeed"`
	History    []float64 `json:"history"` // total speed, last 60 seconds (2 samples a second)
	Running    int       `json:"running"`
	Waiting    int       `json:"waiting"`
	Today      int64     `json:"today"`      // bytes downloaded today
	SpeedLimit int64     `json:"speedLimit"` // the limit for all together now (0 = none), the speed mode counted
	SpeedMode  string    `json:"speedMode"`
	// Schedule: "01:00-07:00" when downloads run only then ("" = any time);
	// Outside: it is not that time now.
	Schedule string `json:"schedule"`
	Outside  bool   `json:"outside"`
	// Held: why every download waits now ("" = it does not), like a full-screen game.
	Held string `json:"held,omitempty"`
}
