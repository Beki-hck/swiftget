package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"swiftget/engine"
	"swiftget/grab"
	"swiftget/video"
)

// Videos: the window asks what a link holds (LookVideo), shows the video
// box, then adds the chosen video(s) (AddVideo).

// VideoView is what the video box shows.
type VideoView struct {
	*video.Info
	Default    string `json:"default"`    // the quality chosen at first
	Remembered string `json:"remembered"` // the remembered quality ("" = none)
	Folder     string `json:"folder"`     // suggested folder
	SoundDir   string `json:"soundDir"`   // suggested folder for sound only
}

// IsVideoLink says whether a link should open the video box.
func (a *App) IsVideoLink(link string) bool { return video.IsVideoLink(link) }

// LookVideo asks yt-dlp what the link holds.
func (a *App) LookVideo(link string) (VideoView, error) {
	t := video.Find()
	if t.YtDlp == "" {
		return VideoView{}, errors.New("Video downloads need yt-dlp, which was not found. Open Settings to see how to get it.")
	}
	link = strings.TrimSpace(link)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if c := a.chromeFor(link); c != nil {
		return a.viewOf(c.info), nil // just looked at from Chrome, with its sign-in
	}
	info, err := LookInfo(ctx, t, link)
	if robotCheck(err) && isYouTube(link) {
		if signed, ok := a.lookWithBrowserSignIn(ctx, t, link); ok {
			return a.viewOf(signed), nil
		}
	}
	if err != nil {
		return VideoView{}, err
	}
	return a.viewOf(info), nil
}

// LookInfo asks yt-dlp what a link holds (the test harness adds a pretend channel).
var LookInfo = func(ctx context.Context, t video.Tools, link string) (*video.Info, error) { return t.Look(ctx, link) }

// viewOf is the video box's view of what a link holds.
func (a *App) viewOf(info *video.Info) VideoView {
	s := a.m.Settings()
	v := VideoView{Info: info, Remembered: s.VideoQuality, Folder: a.m.FolderFor("Videos"), SoundDir: a.m.FolderFor("Music")}
	if info.Playlist {
		v.Folder = filepath.Join(v.Folder, grab.SafeName(info.Title, 80))
		v.SoundDir = filepath.Join(v.SoundDir, grab.SafeName(info.Title, 80))
	}
	v.Default = pickChoice(info.Choices, s.VideoQuality)
	return v
}

// pickChoice: the remembered quality if the video has it, else the best up
// to 1080p (the chosen default), else the first.
func pickChoice(cs []video.Choice, remembered string) string {
	if remembered != "" {
		for _, c := range cs {
			if c.ID == remembered {
				return c.ID
			}
		}
		if h, err := strconv.Atoi(remembered); err == nil {
			for _, c := range cs { // the best below it
				if c.Height > 0 && c.Height <= h {
					return c.ID
				}
			}
		}
	}
	for _, c := range cs {
		if c.Height > 0 && c.Height <= 1080 {
			return c.ID
		}
	}
	if len(cs) > 0 {
		return cs[0].ID
	}
	return "best"
}

// VideoRequest is what the user chose in the video box.
type VideoRequest struct {
	Link     string        `json:"link"`
	Title    string        `json:"title"`
	Quality  string        `json:"quality"` // a Choice ID
	Subs     []string      `json:"subs"`
	Thumb    bool          `json:"thumb"`
	From     string        `json:"from"` // "1:20" (empty = from the start)
	To       string        `json:"to"`
	Folder   string        `json:"folder"`
	Remember bool          `json:"remember"`
	Playlist bool          `json:"playlist"`
	Entries  []video.Entry `json:"entries"` // the ticked videos of a playlist, in order
	// Groups: a channel's ticked lists (its Videos, Live, Shorts, playlists),
	// each in a folder of its own inside Folder.
	Groups  []VideoGroup `json:"groups"`
	Live    bool         `json:"live"`    // record a live stream from now
	Minutes int          `json:"minutes"` // live: stop by itself after this many minutes (0 = when stopped)
}

// AddVideo adds the chosen video, or the ticked videos of a playlist, to the
// download list. It returns how many were added.
// VideoGroup is one ticked list of a channel.
type VideoGroup struct {
	Title   string        `json:"title"`
	URL     string        `json:"url"`
	All     bool          `json:"all"`     // every video of it (not opened in the box, so not listed yet)
	Entries []video.Entry `json:"entries"` // the ticked videos, in order (when opened)
}

// LookList lists the videos of one list of a channel (opened in the box).
var LookList = func(link string) ([]video.Entry, error) {
	t := video.Find()
	if t.YtDlp == "" {
		return nil, errors.New("Video downloads need yt-dlp, which was not found.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	info, err := t.Look(ctx, link)
	if err != nil {
		return nil, err
	}
	if info.Channel {
		var all []video.Entry
		for _, e := range info.Entries {
			all = append(all, e.Entries...)
		}
		return all, nil
	}
	return info.Entries, nil
}

// VideoListEntries lists the videos of one list of a channel.
func (a *App) VideoListEntries(link string) ([]video.Entry, error) {
	if !webLink(strings.TrimSpace(link)) {
		return nil, errors.New("That is not a web link.")
	}
	l, err := LookList(strings.TrimSpace(link))
	if err == nil && len(l) == 0 {
		return nil, errors.New("This list is empty (or its videos are private).")
	}
	return l, err
}

func (a *App) AddVideo(r VideoRequest) (int, error) {
	v := engine.Video{Subs: r.Subs, Thumb: r.Thumb}
	switch q := r.Quality; q {
	case "mp3", "m4a":
		v.Audio = q
	case "best", "":
	default:
		h, err := strconv.Atoi(q)
		if err != nil || h <= 0 {
			return 0, errors.New("Choose a quality.")
		}
		v.Height = h
	}
	var err error
	if v.From, err = video.ParseTime(r.From); err != nil {
		return 0, errors.New("From: write a time like 1:20 or 1:02:03.")
	}
	if v.To, err = video.ParseTime(r.To); err != nil {
		return 0, errors.New("To: write a time like 1:20 or 1:02:03.")
	}
	if v.To > 0 && v.To <= v.From {
		return 0, errors.New("The end of the piece must come after its start.")
	}
	folder := strings.TrimSpace(r.Folder)
	if folder != "" && !filepath.IsAbs(folder) {
		return 0, errors.New(`Choose a full folder path, like D:\Downloads\Videos.`)
	}
	if r.Remember {
		s := a.m.Settings()
		s.VideoQuality = r.Quality
		if _, err := a.m.SetSettings(s); err != nil {
			return 0, err
		}
	}
	if r.Live {
		if r.Minutes < 0 || r.Minutes > 1440 {
			return 0, errors.New("Write whole minutes from 1 to 1440, or leave it empty.")
		}
		v.Live, v.Minutes, v.Subs, v.Thumb, v.Audio, v.From, v.To = true, r.Minutes, nil, false, "", 0, 0
		// The time it started goes in the name: the same stream can be recorded again later.
		title := LiveTitle(r.Title, time.Now())
		if _, err := a.addOne(r.Link, title, v, folder); err != nil {
			return 0, err
		}
		return 1, nil
	}
	if !r.Playlist && video.ListLink(r.Link) {
		return 0, errors.New("This is a link to a channel or playlist, not one video: paste it again to choose its videos.")
	}
	if !r.Playlist {
		_, err := a.addOne(r.Link, strings.TrimSpace(r.Title), v, folder)
		if err != nil {
			return 0, err
		}
		return 1, nil
	}
	if len(r.Groups) > 0 {
		added := 0
		for _, g := range r.Groups {
			entries := g.Entries
			if g.All && len(entries) == 0 {
				l, err := LookList(g.URL)
				if err != nil {
					return added, fmt.Errorf("%s: %w", g.Title, err)
				}
				entries = l
			}
			if len(entries) == 0 {
				continue
			}
			dir := folder
			if dir != "" {
				dir = filepath.Join(dir, grab.SafeName(g.Title, 80))
			}
			n, err := a.addList(entries, v, dir, strings.TrimSpace(r.Title)+" - "+strings.TrimSpace(g.Title))
			added += n
			if err != nil {
				return added, err
			}
		}
		if added == 0 {
			return 0, errors.New("Tick at least one video.")
		}
		return added, nil
	}
	if len(r.Entries) == 0 {
		return 0, errors.New("Tick at least one video.")
	}
	return a.addList(r.Entries, v, folder, strings.TrimSpace(r.Title))
}

// addList adds the videos of one list, numbered in order, as one group.
func (a *App) addList(entries []video.Entry, v engine.Video, folder, set string) (int, error) {
	width := len(strconv.Itoa(len(entries)))
	if width < 2 {
		width = 2
	}
	added := 0
	for i, e := range entries {
		if e.List {
			continue // never a list as if it were one video
		}
		vv := v
		vv.Subs = append([]string(nil), v.Subs...)
		vv.Title = fmt.Sprintf("%0*d - %s", width, i+1, strings.TrimSpace(e.Title))
		if _, err := a.m.AddWith(engine.AddOptions{URL: e.URL, Video: &vv, Dir: folder, Set: set}); err != nil {
			return added, err
		}
		added++
	}
	return added, nil
}

// VideoToolsInfo is what Settings shows about yt-dlp and ffmpeg.
type VideoToolsInfo struct {
	YtDlp   string `json:"ytdlp"`   // path ("" = not found)
	FFmpeg  string `json:"ffmpeg"`  // path ("" = not found)
	Version string `json:"version"` // yt-dlp's version
	Checked string `json:"checked"` // when SwiftGet last looked for an update
	Quality string `json:"quality"` // remembered video quality
}

var (
	updMu      sync.Mutex
	updDataDir string
)

func (a *App) checkedFile() string {
	updMu.Lock()
	defer updMu.Unlock()
	if updDataDir == "" {
		return ""
	}
	return filepath.Join(updDataDir, "yt-dlp-checked.txt")
}

// VideoTools tells Settings about the helper programs.
func (a *App) VideoTools() VideoToolsInfo {
	t := video.Find()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	info := VideoToolsInfo{YtDlp: t.YtDlp, FFmpeg: t.FFmpeg, Quality: a.m.Settings().VideoQuality}
	if t.YtDlp != "" {
		info.Version = t.Version(ctx)
	}
	if f := a.checkedFile(); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			info.Checked = strings.TrimSpace(string(b))
		}
	}
	return info
}

// UpdateYtDlp brings yt-dlp up to date now.
func (a *App) UpdateYtDlp() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	v, err := video.Find().Update(ctx)
	if f := a.checkedFile(); f != "" {
		_ = os.WriteFile(f, []byte(time.Now().Format("2 Jan 2006 15:04")), 0o644)
	}
	return v, err
}

// ForgetVideoQuality makes the video box show again for every video.
func (a *App) ForgetVideoQuality() error {
	s := a.m.Settings()
	s.VideoQuality = ""
	_, err := a.m.SetSettings(s)
	return err
}

// StartVideoUpdates keeps yt-dlp up to date: once a day, in the background
// (called by main; dataDir holds when it last looked).
func StartVideoUpdates(a *App, dataDir string) {
	updMu.Lock()
	updDataDir = dataDir
	updMu.Unlock()
	go func() {
		time.Sleep(20 * time.Second) // let the window open first
		f := a.checkedFile()
		if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) < 24*time.Hour {
			return
		}
		if video.Find().YtDlp == "" {
			return
		}
		_, _ = a.UpdateYtDlp()
	}()
}

// endsWithTime: yt-dlp already adds the date and time to a live stream's title.
var endsWithTime = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}[:_-]\d{2}$`)

// LiveTitle is a recording's name: the title with the time it started.
func LiveTitle(title string, now time.Time) string {
	t := strings.TrimSpace(title)
	if endsWithTime.MatchString(t) {
		return t
	}
	return strings.TrimSpace(t + " " + now.Format("2006-01-02 15-04"))
}
