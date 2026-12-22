// Package video talks to yt-dlp (which knows how to find the real video on
// YouTube and 1,000+ other sites) and ffmpeg (which joins picture and sound,
// cuts a piece out, and makes MP3s). SwiftGet's engine does the downloading
// itself, with many connections; see engine/video.go.
package video

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"swiftget/internal/proc"
	"syscall"
	"time"

	"swiftget/engine"
)

// Tools are the two helper programs.
type Tools struct {
	YtDlp  string // full path of yt-dlp.exe ("" = not found)
	FFmpeg string // full path of ffmpeg.exe ("" = not found)
}

// Find looks for yt-dlp and ffmpeg: SWIFTGET_YTDLP / SWIFTGET_FFMPEG, next
// to SwiftGet.exe (tools\), D:\Tools, then the PATH.
func Find() Tools {
	exeDir := ""
	if p, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(p)
	}
	pick := func(env string, names ...string) string {
		if p := os.Getenv(env); p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		for _, n := range names {
			if n == "" {
				continue
			}
			if _, err := os.Stat(n); err == nil {
				return n
			}
		}
		if p, err := exec.LookPath(filepath.Base(names[len(names)-1])); err == nil {
			return p
		}
		return ""
	}
	return Tools{
		YtDlp:  pick("SWIFTGET_YTDLP", filepath.Join(exeDir, "tools", "yt-dlp.exe"), `D:\Tools\yt-dlp\yt-dlp.exe`, "yt-dlp.exe"),
		FFmpeg: pick("SWIFTGET_FFMPEG", filepath.Join(exeDir, "tools", "ffmpeg.exe"), `D:\Tools\ffmpeg\bin\ffmpeg.exe`, "ffmpeg.exe"),
	}
}

// Ready says whether videos can be downloaded.
func (t Tools) Ready() bool { return t.YtDlp != "" && t.FFmpeg != "" }

func hidden(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // no black window
}

// run runs yt-dlp and returns what it printed.
func (t Tools) run(ctx context.Context, args ...string) ([]byte, error) {
	return t.runAs(ctx, Access{}, args...)
}

// runAs runs yt-dlp with a sign-in and the page the video was watched on.
func (t Tools) runAs(ctx context.Context, acc Access, args ...string) ([]byte, error) {
	if t.YtDlp == "" {
		return nil, errors.New("yt-dlp was not found")
	}
	base := []string{"--no-warnings", "--no-color", "--ignore-config", "--no-cache-dir"}
	if t.FFmpeg != "" {
		base = append(base, "--ffmpeg-location", t.FFmpeg)
	}
	more, done, err := acc.args()
	if err != nil {
		return nil, err
	}
	defer done()
	base = append(base, more...)
	cmd := exec.CommandContext(ctx, t.YtDlp, append(base, args...)...)
	proc.Guard(cmd) // stopping ends every copy it started
	hidden(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, explain(errb.String())
	}
	return out.Bytes(), nil
}

// explain turns yt-dlp's error text into plain words.
func explain(stderr string) error {
	msg := ""
	for _, l := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "ERROR:") {
			msg = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "ERROR:"))
		}
	}
	if msg == "" {
		msg = strings.TrimSpace(stderr)
	}
	low := strings.ToLower(msg)
	perm := engine.Fatal
	switch {
	case strings.Contains(low, "unsupported url"):
		return perm("SwiftGet found no video on this page. Check the link, or open the page in Chrome and play the video.")
	case strings.Contains(low, "drm"):
		return perm("This video is protected against copying (DRM), like Netflix. SwiftGet does not download those.")
	case strings.Contains(low, "private video"):
		return perm("This video is private: only people the owner chose can watch it.")
	case strings.Contains(low, "sign in to confirm your age") || strings.Contains(low, "age-restricted"):
		return perm("This video is only for signed-in adults. Sign in to the site in Chrome, then use the Download button on the video.")
	case strings.Contains(low, "sign in to confirm") || strings.Contains(low, "not a bot"):
		return errors.New("YouTube asks to confirm you are not a robot. Sign in to YouTube in your browser (with the SwiftGet extension), then try again; or try again in a while.")
	case strings.Contains(low, "members-only") || strings.Contains(low, "join this channel"):
		return perm("This video is only for paying members of the channel.")
	case strings.Contains(low, "video unavailable") || strings.Contains(low, "has been removed") || strings.Contains(low, "http error 404"):
		return perm("The video is not there any more (removed or the link is wrong).")
	case strings.Contains(low, "requested format is not available"):
		return perm("That quality is not available for this video. Choose another one.")
	case strings.Contains(low, "http error 403") || strings.Contains(low, "http error 401"):
		return perm("The site refused to show the video. If you must be signed in to watch it, open it in Chrome and use the Download button on the video.")
	case strings.Contains(low, "unable to download") || strings.Contains(low, "getaddrinfo") || strings.Contains(low, "timed out"):
		return errors.New("The site could not be reached. Check the internet connection.")
	}
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	return errors.New(msg)
}

// ---------- looking at a link ----------

// Choice is one quality the window offers.
type Choice struct {
	ID     string `json:"id"`     // "1080", "720", ..., "best", "mp3", "m4a"
	Label  string `json:"label"`  // "1080p", "Sound only (MP3)"
	Height int    `json:"height"` // 0 for sound or "best"
	Audio  string `json:"audio"`  // "mp3", "m4a" or ""
	Size   int64  `json:"size"`   // about this many bytes (0 = not known)
}

// Sub is a subtitle language.
type Sub struct {
	Lang string `json:"lang"`
	Name string `json:"name"`
	Auto bool   `json:"auto"` // made by the site's speech recognition
}

// Entry is one video of a playlist.
type Entry struct {
	URL      string  `json:"url"`
	Title    string  `json:"title"`
	Duration float64 `json:"duration"`
	// List: this entry is itself a list of videos (a channel's Videos / Live /
	// Shorts, or one of its playlists). Entries are its videos when yt-dlp
	// already gave them (nil = look at URL to get them); Count is how many
	// videos it has (0 = not known yet).
	List    bool    `json:"list,omitempty"`
	Count   int     `json:"count,omitempty"`
	Entries []Entry `json:"entries,omitempty"`
}

// Info is what a link holds: one video, or a playlist / channel.
type Info struct {
	URL      string   `json:"url"`
	Title    string   `json:"title"`
	Site     string   `json:"site"`
	Uploader string   `json:"uploader"`
	Thumb    string   `json:"thumb"`
	Duration float64  `json:"duration"`
	Live     bool     `json:"live"`
	Choices  []Choice `json:"choices"`
	Subs     []Sub    `json:"subs"`
	Playlist bool     `json:"playlist"`
	// Channel: the entries are lists (a channel: its Videos, Live, Shorts and
	// playlists), each with ticks of its own (user request, 7 Dec).
	Channel bool    `json:"channel"`
	Entries []Entry `json:"entries"`
}

type ytFormat struct {
	ID         string            `json:"format_id"`
	URL        string            `json:"url"`
	Ext        string            `json:"ext"`
	VCodec     string            `json:"vcodec"`
	ACodec     string            `json:"acodec"`
	Height     int               `json:"height"`
	Size       float64           `json:"filesize"`
	SizeApprox float64           `json:"filesize_approx"`
	TBR        float64           `json:"tbr"`
	Protocol   string            `json:"protocol"`
	Headers    map[string]string `json:"http_headers"`
	HasDRM     any               `json:"has_drm"`
}

func (f ytFormat) size() int64 {
	if f.Size > 0 {
		return int64(f.Size)
	}
	return int64(f.SizeApprox)
}
func (f ytFormat) video() bool { return f.VCodec != "none" && (f.VCodec != "" || f.Height > 0) }
func (f ytFormat) audio() bool { return f.ACodec != "none" && f.ACodec != "" }
func (f ytFormat) direct() bool {
	return f.Protocol == "http" || f.Protocol == "https" || f.Protocol == ""
}

type ytInfo struct {
	Type       string                      `json:"_type"`
	ID         string                      `json:"id"`
	Title      string                      `json:"title"`
	Extractor  string                      `json:"extractor_key"`
	Domain     string                      `json:"webpage_url_domain"`
	WebURL     string                      `json:"webpage_url"`
	URL        string                      `json:"url"`
	Uploader   string                      `json:"uploader"`
	Channel    string                      `json:"channel"`
	Thumbnail  string                      `json:"thumbnail"`
	Duration   float64                     `json:"duration"`
	IsLive     bool                        `json:"is_live"`
	HasDRM     bool                        `json:"_has_drm"`
	Language   string                      `json:"language"`
	Formats    []ytFormat                  `json:"formats"`
	Requested  []ytFormat                  `json:"requested_formats"`
	FormatID   string                      `json:"format_id"`
	Ext        string                      `json:"ext"`
	VCodec     string                      `json:"vcodec"`
	ACodec     string                      `json:"acodec"`
	Protocol   string                      `json:"protocol"`
	Size       float64                     `json:"filesize"`
	SizeApprox float64                     `json:"filesize_approx"`
	Headers    map[string]string           `json:"http_headers"`
	Subtitles  map[string][]map[string]any `json:"subtitles"`
	AutoSubs   map[string][]map[string]any `json:"automatic_captions"`
	Entries    []ytInfo                    `json:"entries"`
	IEKey      string                      `json:"ie_key"`
	Count      int                         `json:"playlist_count"`
}

// Look asks yt-dlp what the link holds (no downloading).
func (t Tools) Look(ctx context.Context, link string) (*Info, error) {
	return t.LookAs(ctx, link, Access{}, false)
}

// LookAs is Look with a sign-in; single = only the video, even when the link
// also names a playlist (a YouTube video watched inside a playlist).
func (t Tools) LookAs(ctx context.Context, link string, acc Access, single bool) (*Info, error) {
	args := []string{"-J", "--flat-playlist"}
	if single {
		args = append(args, "--no-playlist")
	}
	out, err := t.runAs(ctx, acc, append(args, "--", link)...)
	if err != nil {
		return nil, err
	}
	info, err := parseLook(out, link)
	if err != nil {
		return nil, err
	}
	// A YouTube channel: its playlists come from its "playlists" page.
	if root := channelRoot(info); root != "" {
		if more, err := t.runAs(ctx, acc, "-J", "--flat-playlist", "--", root+"/playlists"); err == nil {
			if pl, err := parseLook(more, root+"/playlists"); err == nil && pl.Channel {
				info.Entries = append(info.Entries, pl.Entries...)
			}
		}
	}
	return info, nil
}

// parseLook reads yt-dlp's answer for a link.
func parseLook(out []byte, link string) (*Info, error) {
	var y ytInfo
	if err := json.Unmarshal(out, &y); err != nil {
		return nil, errors.New("yt-dlp gave an answer SwiftGet could not read")
	}
	info := &Info{URL: link, Title: strings.TrimSpace(y.Title), Uploader: firstOf(y.Uploader, y.Channel),
		Thumb: y.Thumbnail, Duration: y.Duration, Live: y.IsLive, Site: siteName(y, link)}
	if info.Title == "" {
		info.Title = "Video"
	}
	if y.Type == "playlist" || len(y.Entries) > 0 {
		info.Playlist = true
		info.URL = firstOf(y.WebURL, link)
		var loose []Entry
		for _, e := range y.Entries {
			u := firstOf(e.URL, e.WebURL)
			if u == "" {
				continue
			}
			title := firstOf(strings.TrimSpace(e.Title), "Video")
			if e.Type == "playlist" || e.IEKey == "YoutubeTab" || ListLink(u) {
				// A list inside: a channel's tab (its videos come with it) or a playlist (looked at when opened).
				le := Entry{URL: u, Title: strings.TrimSpace(strings.TrimPrefix(title, info.Title+" - ")), List: true, Count: e.Count}
				if e.Type == "playlist" {
					le.Entries = []Entry{}
					for _, x := range e.Entries {
						if xu := firstOf(x.URL, x.WebURL); xu != "" && x.Type != "playlist" && x.IEKey != "YoutubeTab" {
							le.Entries = append(le.Entries, Entry{URL: xu, Title: firstOf(strings.TrimSpace(x.Title), "Video"), Duration: x.Duration})
						}
					}
					le.Count = len(le.Entries)
					if le.Count == 0 {
						continue // an empty tab
					}
				}
				info.Channel = true
				info.Entries = append(info.Entries, le)
				continue
			}
			loose = append(loose, Entry{URL: u, Title: title, Duration: e.Duration})
		}
		if info.Channel && len(loose) > 0 {
			info.Entries = append([]Entry{{URL: info.URL, Title: "Other videos", List: true, Count: len(loose), Entries: loose}}, info.Entries...)
		} else if !info.Channel {
			info.Entries = loose
		}
		if len(info.Entries) == 0 {
			return nil, errors.New("This playlist is empty (or its videos are private).")
		}
		info.Choices = standardChoices()
		info.Subs = []Sub{}
		return info, nil
	}
	if y.HasDRM {
		return nil, errors.New("This video is protected against copying (DRM), like Netflix. SwiftGet does not download those.")
	}
	info.Entries = []Entry{}
	info.Choices = choicesOf(y)
	info.Subs = subsOf(y)
	return info, nil
}

// ListLink says whether a link is a list of videos rather than one video:
// a YouTube playlist, or a channel or one of its tabs.
func ListLink(link string) bool {
	u, err := url.Parse(link)
	if err != nil {
		return false
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	h = strings.TrimPrefix(h, "m.")
	if h != "youtube.com" && h != "music.youtube.com" {
		return false
	}
	p := strings.TrimSuffix(u.Path, "/")
	if p == "/playlist" {
		return true
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	switch {
	case len(parts) >= 1 && strings.HasPrefix(parts[0], "@"):
		return true
	case len(parts) >= 2 && (parts[0] == "channel" || parts[0] == "c" || parts[0] == "user"):
		return true
	}
	return false
}

// channelRoot is the YouTube channel's own address when the link was the
// channel itself (its tabs), else "".
func channelRoot(info *Info) string {
	if !info.Channel {
		return ""
	}
	u, err := url.Parse(info.URL)
	if err != nil {
		return ""
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if h != "youtube.com" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch {
	case len(parts) == 1 && strings.HasPrefix(parts[0], "@"):
	case len(parts) == 2 && (parts[0] == "channel" || parts[0] == "c" || parts[0] == "user"):
	default:
		return ""
	}
	return "https://www.youtube.com/" + strings.Join(parts, "/")
}

func firstOf(s ...string) string {
	for _, x := range s {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}

func siteName(y ytInfo, link string) string {
	if y.Domain != "" {
		return strings.TrimPrefix(y.Domain, "www.")
	}
	if u, err := url.Parse(link); err == nil {
		return strings.TrimPrefix(u.Hostname(), "www.")
	}
	return y.Extractor
}

// StandardChoices are the qualities offered for a list of videos.
func StandardChoices() []Choice { return standardChoices() }

func standardChoices() []Choice {
	var out []Choice
	for _, h := range []int{2160, 1440, 1080, 720, 480, 360} {
		out = append(out, Choice{ID: strconv.Itoa(h), Label: label(h), Height: h})
	}
	return append(out, Choice{ID: "mp3", Label: "Sound only (MP3)", Audio: "mp3"}, Choice{ID: "m4a", Label: "Sound only (M4A, original quality)", Audio: "m4a"})
}

func label(h int) string {
	switch h {
	case 4320:
		return "4320p (8K)"
	case 2160:
		return "2160p (4K)"
	case 1440:
		return "1440p (2K)"
	}
	return strconv.Itoa(h) + "p"
}

// choicesOf lists the qualities a video has, best first, each with about
// how big the file will be (best picture of that height + best sound).
func choicesOf(y ytInfo) []Choice {
	// Sites that do not say the size: about bitrate x length.
	for i := range y.Formats {
		if f := &y.Formats[i]; f.size() == 0 && f.TBR > 0 && y.Duration > 0 {
			f.SizeApprox = f.TBR * 1000 / 8 * y.Duration
		}
	}
	bestAudio := int64(0)
	for _, f := range y.Formats {
		if f.audio() && !f.video() && f.size() > bestAudio {
			bestAudio = f.size()
		}
	}
	byHeight := map[int]int64{}
	for _, f := range y.Formats {
		if !f.video() || f.Height <= 0 {
			continue
		}
		s := f.size()
		if !f.audio() && s > 0 && bestAudio > 0 {
			s += bestAudio
		}
		if cur, ok := byHeight[f.Height]; !ok || s > cur {
			byHeight[f.Height] = s
		}
	}
	var hs []int
	for h := range byHeight {
		hs = append(hs, h)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(hs)))
	var out []Choice
	for _, h := range hs {
		out = append(out, Choice{ID: strconv.Itoa(h), Label: label(h), Height: h, Size: byHeight[h]})
	}
	if len(out) == 0 {
		out = append(out, Choice{ID: "best", Label: "Best quality", Size: int64(firstNum(y.Size, y.SizeApprox))})
	}
	hasAudio := bestAudio > 0
	for _, f := range y.Formats {
		hasAudio = hasAudio || f.audio() || (f.ACodec == "" && f.VCodec == "") // the site did not say: it may well have sound
	}
	if hasAudio || len(y.Formats) == 0 {
		out = append(out, Choice{ID: "mp3", Label: "Sound only (MP3)", Audio: "mp3", Size: bestAudio},
			Choice{ID: "m4a", Label: "Sound only (M4A, original quality)", Audio: "m4a", Size: bestAudio})
	}
	return out
}

func firstNum(a ...float64) float64 {
	for _, x := range a {
		if x > 0 {
			return x
		}
	}
	return 0
}

var langNames = map[string]string{"en": "English", "am": "Amharic", "ar": "Arabic", "de": "German", "es": "Spanish",
	"fr": "French", "it": "Italian", "ja": "Japanese", "ko": "Korean", "pt": "Portuguese", "ru": "Russian", "zh": "Chinese",
	"tr": "Turkish", "hi": "Hindi", "nl": "Dutch", "pl": "Polish", "sv": "Swedish", "uk": "Ukrainian", "ti": "Tigrinya", "om": "Oromo"}

// subsOf lists the subtitles: the real ones, plus the automatic ones in the
// video's own language and in English.
func subsOf(y ytInfo) []Sub {
	out := []Sub{}
	seen := map[string]bool{}
	name := func(lang string, list []map[string]any) string {
		for _, s := range list {
			if n, ok := s["name"].(string); ok && n != "" {
				return n
			}
		}
		base := strings.SplitN(lang, "-", 2)[0]
		if n := langNames[base]; n != "" {
			return n
		}
		return lang
	}
	var langs []string
	for l := range y.Subtitles {
		langs = append(langs, l)
	}
	sort.Strings(langs)
	for _, l := range langs {
		if l == "live_chat" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, Sub{Lang: l, Name: name(l, y.Subtitles[l])})
	}
	for _, l := range []string{y.Language + "-orig", y.Language, "en-orig", "en"} {
		if l == "" || l == "-orig" || seen[strings.TrimSuffix(l, "-orig")] {
			continue
		}
		if _, ok := y.AutoSubs[l]; ok {
			seen[strings.TrimSuffix(l, "-orig")] = true
			out = append(out, Sub{Lang: l, Name: name(strings.TrimSuffix(l, "-orig"), nil) + " (automatic)", Auto: true})
		}
	}
	return out
}

// ---------- for the engine ----------

const directOnly = "[protocol~='^https?$']"

// selector is what yt-dlp is asked for: the best picture up to the chosen
// height plus the best sound, preferring MP4/M4A (they play everywhere),
// and links SwiftGet can download in parts itself.
func selector(v engine.Video) (format, sortBy string) {
	if v.Formats != "" {
		return v.Formats, ""
	}
	if v.Audio != "" {
		return "ba" + directOnly + "/ba/b", "ext:m4a"
	}
	if v.Live { // one stream with picture and sound is simplest to record
		sortBy = "proto:m3u8"
		if v.Height > 0 {
			sortBy = "res:" + strconv.Itoa(v.Height) + "," + sortBy
		}
		return "b/bv*+ba", sortBy
	}
	sortBy = "ext:mp4:m4a"
	if v.Height > 0 {
		sortBy = "res:" + strconv.Itoa(v.Height) + "," + sortBy
	}
	return "bv*" + directOnly + "+ba" + directOnly + "/b" + directOnly + "/bv*+ba/b", sortBy
}

func (t Tools) ask(v engine.Video) []string {
	f, s := selector(v)
	args := []string{"-J", "--no-playlist", "-f", f}
	if s != "" {
		args = append(args, "-S", s)
	}
	return append(args, "--", v.Page)
}

// Engine is the engine.VideoTool made of these tools.
type Engine struct {
	Tools Tools
}

// Resolve finds the streams' links.
func (e *Engine) Resolve(ctx context.Context, v engine.Video) ([]engine.VideoLink, error) {
	out, err := e.Tools.runAs(ctx, AccessOf(v), e.Tools.ask(v)...)
	if err != nil {
		if v.Formats != "" && strings.Contains(err.Error(), "not available") {
			// The site changed its streams: choose again.
			v.Formats = ""
			out, err = e.Tools.runAs(ctx, AccessOf(v), e.Tools.ask(v)...)
		}
		if err != nil {
			return nil, err
		}
	}
	var y ytInfo
	if err := json.Unmarshal(out, &y); err != nil {
		return nil, errors.New("yt-dlp gave an answer SwiftGet could not read")
	}
	if y.HasDRM {
		return nil, engine.Fatal("This video is protected against copying (DRM). SwiftGet does not download those.")
	}
	fs := y.Requested
	if len(fs) == 0 {
		fs = []ytFormat{{ID: y.FormatID, URL: y.URL, Ext: y.Ext, VCodec: y.VCodec, ACodec: y.ACodec,
			Protocol: y.Protocol, Size: y.Size, SizeApprox: y.SizeApprox, Headers: y.Headers}}
	}
	var links []engine.VideoLink
	whole := false
	for _, f := range fs {
		kind := "both"
		switch {
		case !f.video():
			kind = "audio"
		case !f.audio():
			kind = "video"
		}
		if !f.direct() || f.URL == "" {
			whole = true
		}
		links = append(links, engine.VideoLink{ID: f.ID, Kind: kind, Ext: f.Ext, URL: f.URL, Size: f.size(), Headers: f.Headers})
	}
	if whole && !v.Live {
		var ids []string
		for _, l := range links {
			ids = append(ids, l.ID)
		}
		return []engine.VideoLink{{ID: strings.Join(ids, "+"), Kind: "both", Ext: "mp4", Whole: true}}, nil
	}
	return links, nil
}

var progressLine = regexp.MustCompile(`^SGP (\d+|NA) (\d+|NA) (\d+|NA)`)

// Fetch lets yt-dlp download the video itself (pieces), into out.
func (e *Engine) Fetch(ctx context.Context, v engine.Video, out string, progress func(done, total int64)) error {
	t := e.Tools
	f, s := selector(v)
	args := []string{"--no-warnings", "--no-color", "--ignore-config", "--no-cache-dir", "--no-playlist", "--newline",
		"--no-part", "--no-mtime", "--concurrent-fragments", "4", "-f", f,
		"--progress-template", "download:SGP %(progress.downloaded_bytes)s %(progress.total_bytes)s %(progress.total_bytes_estimate)s",
		"--merge-output-format", "mp4", "-o", out}
	if s != "" {
		args = append(args, "-S", s)
	}
	if t.FFmpeg != "" {
		args = append(args, "--ffmpeg-location", t.FFmpeg)
	}
	more, done, err := AccessOf(v).args()
	if err != nil {
		return err
	}
	defer done()
	args = append(append(args, more...), "--", v.Page)
	cmd := exec.CommandContext(ctx, t.YtDlp, args...)
	proc.Guard(cmd) // stopping ends every copy it started
	hidden(cmd)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(pipe)
	for sc.Scan() {
		m := progressLine.FindStringSubmatch(strings.TrimSpace(sc.Text()))
		if m == nil {
			continue
		}
		done, _ := strconv.ParseInt(m[1], 10, 64)
		total, _ := strconv.ParseInt(m[2], 10, 64)
		if total <= 0 {
			total, _ = strconv.ParseInt(m[3], 10, 64)
		}
		progress(done, total)
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return explain(errb.String())
	}
	if _, err := os.Stat(out); err != nil {
		return errors.New("yt-dlp finished but left no file")
	}
	if fi, _ := os.Stat(out); fi != nil {
		progress(fi.Size(), fi.Size())
	}
	return nil
}

// Finish joins the streams (and cuts, converts, saves the extras).
func (e *Engine) Finish(ctx context.Context, v engine.Video, files []string, outBase string) (string, string, error) {
	t := e.Tools
	if t.FFmpeg == "" {
		return "", "", errors.New("ffmpeg was not found")
	}
	var args []string
	args = append(args, "-hide_banner", "-loglevel", "error", "-y")
	for _, f := range files {
		args = append(args, "-i", f)
	}
	for i := range files {
		args = append(args, "-map", strconv.Itoa(i))
	}
	if v.From > 0 {
		args = append(args, "-ss", secs(v.From))
	}
	if v.To > 0 && v.To > v.From {
		args = append(args, "-to", secs(v.To))
	}
	var tries [][]string
	switch v.Audio {
	case "mp3":
		tries = [][]string{{"-vn", "-c:a", "libmp3lame", "-q:a", "2", outBase + ".mp3"}}
	case "m4a":
		tries = [][]string{{"-vn", "-c:a", "copy", outBase + ".m4a"}, {"-vn", "-c:a", "aac", "-b:a", "192k", outBase + ".m4a"}}
	default:
		// MP4 plays everywhere; if the streams do not fit in MP4, MKV takes anything.
		tries = [][]string{{"-c", "copy", "-movflags", "+faststart", outBase + ".mp4"}, {"-c", "copy", outBase + ".mkv"}}
	}
	var lastErr error
	out := ""
	for _, tail := range tries {
		o := tail[len(tail)-1]
		cmd := exec.CommandContext(ctx, t.FFmpeg, append(append([]string{}, args...), tail...)...)
		proc.Guard(cmd) // stopping ends every copy it started
		hidden(cmd)
		var errb bytes.Buffer
		cmd.Stderr = &errb
		if err := cmd.Run(); err != nil {
			_ = os.Remove(o)
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			lastErr = errors.New(strings.TrimSpace(errb.String()))
			continue
		}
		out = o
		break
	}
	if out == "" {
		return "", "", lastErr
	}
	note := ""
	if len(v.Subs) > 0 || v.Thumb {
		if err := e.extras(ctx, v, outBase); err != nil {
			if ctx.Err() != nil {
				return "", "", ctx.Err()
			}
			note = "The video is saved, but its subtitles or picture could not be: " + err.Error()
		}
	}
	return out, note, nil
}

// extras saves subtitles (as .srt) and the picture (as .jpg) next to the video.
func (e *Engine) extras(ctx context.Context, v engine.Video, outBase string) error {
	args := []string{"--skip-download", "--no-playlist", "-o", outBase + ".%(ext)s"}
	if len(v.Subs) > 0 {
		args = append(args, "--write-subs", "--write-auto-subs", "--sub-langs", strings.Join(v.Subs, ","), "--convert-subs", "srt")
	}
	if v.Thumb {
		args = append(args, "--write-thumbnail", "--convert-thumbnails", "jpg")
	}
	args = append(args, "--", v.Page)
	cctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	_, err := e.Tools.runAs(cctx, AccessOf(v), args...)
	return err
}

func secs(f float64) string { return strconv.FormatFloat(f, 'f', 3, 64) }

// ParseTime reads "1:20", "01:02:03", "95" or "1:20.5" as seconds.
func ParseTime(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	parts := strings.Split(s, ":")
	if len(parts) > 3 {
		return 0, fmt.Errorf("%q is not a time like 1:20", s)
	}
	total := 0.0
	for i, p := range parts {
		n, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || n < 0 || (i > 0 && n >= 60) {
			return 0, fmt.Errorf("%q is not a time like 1:20", s)
		}
		total = total*60 + n
	}
	return total, nil
}

// Version is yt-dlp's version ("" if it does not run).
func (t Tools) Version(ctx context.Context) string {
	out, err := t.run(ctx, "--version")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Update brings yt-dlp up to date (sites change often, and an old yt-dlp
// stops working). It returns the version after.
func (t Tools) Update(ctx context.Context) (string, error) {
	if t.YtDlp == "" {
		return "", errors.New("yt-dlp was not found")
	}
	cmd := exec.CommandContext(ctx, t.YtDlp, "-U", "--no-color")
	proc.Guard(cmd) // stopping ends every copy it started
	hidden(cmd)
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	if err := cmd.Run(); err != nil {
		return t.Version(ctx), errors.New("could not update yt-dlp: " + lastLine(b.String()))
	}
	return t.Version(ctx), nil
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(l[len(l)-1])
}

// known video sites: a link to one of these opens the video box.
var videoSites = []string{"youtube.com", "youtu.be", "youtube-nocookie.com", "vimeo.com", "dailymotion.com", "dai.ly",
	"tiktok.com", "twitter.com", "x.com", "facebook.com", "fb.watch", "instagram.com", "twitch.tv", "soundcloud.com",
	"bilibili.com", "reddit.com", "v.redd.it", "rumble.com", "odysee.com", "bandcamp.com", "vk.com", "ok.ru",
	"streamable.com", "ted.com", "archive.org", "bitchute.com", "mixcloud.com", "nicovideo.jp", "9gag.com", "imgur.com",
	"pinterest.com", "linkedin.com", "threads.net", "kick.com", "loom.com", "wistia.com", "brightcove.com", "nebula.tv"}

// ExtraSites are more host names treated as video sites (tests).
var ExtraSites []string

// IsVideoLink says whether a link is a video page (or a video stream list).
func IsVideoLink(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	p := strings.ToLower(u.Path)
	if strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".mpd") {
		return true
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	h = strings.TrimPrefix(h, "m.")
	for _, list := range [][]string{videoSites, ExtraSites} {
		for _, s := range list {
			if h == s || strings.HasSuffix(h, "."+s) {
				return true
			}
		}
	}
	return false
}

// Found is one video a search found.
type Found struct {
	URL      string  `json:"url"`
	Title    string  `json:"title"`
	Uploader string  `json:"uploader"`
	Thumb    string  `json:"thumb"`
	Duration float64 `json:"duration"`
	Views    int64   `json:"views"`
	Live     bool    `json:"live"`
}

type ytThumb struct {
	URL   string `json:"url"`
	Width int    `json:"width"`
}

type ytFound struct {
	URL        string    `json:"url"`
	WebURL     string    `json:"webpage_url"`
	ID         string    `json:"id"`
	IEKey      string    `json:"ie_key"`
	Title      string    `json:"title"`
	Uploader   string    `json:"uploader"`
	Channel    string    `json:"channel"`
	Thumbnail  string    `json:"thumbnail"`
	Thumbnails []ytThumb `json:"thumbnails"`
	Duration   float64   `json:"duration"`
	Views      int64     `json:"view_count"`
	LiveStatus string    `json:"live_status"`
}

// SearchQuery is what yt-dlp is asked for a YouTube search of max videos.
func SearchQuery(words string, max int) string {
	return "ytsearch" + strconv.Itoa(max) + ":" + strings.TrimSpace(words)
}

// SearchList asks yt-dlp for the videos of a search ("ytsearch20:green tea")
// or of a playlist link, without looking at each video.
func (t Tools) SearchList(ctx context.Context, target string, max int) ([]Found, error) {
	out, err := t.run(ctx, "-J", "--flat-playlist", "--playlist-end", strconv.Itoa(max), "--", target)
	if err != nil {
		return nil, err
	}
	return ParseFound(out)
}

func ParseFound(out []byte) ([]Found, error) {
	var y struct {
		Entries []ytFound `json:"entries"`
	}
	if err := json.Unmarshal(out, &y); err != nil {
		return nil, errors.New("yt-dlp gave an answer SwiftGet could not read")
	}
	list := []Found{}
	for _, e := range y.Entries {
		u := firstOf(e.WebURL, e.URL)
		if e.IEKey == "Youtube" && e.ID != "" && !strings.HasPrefix(u, "http") {
			u = "https://www.youtube.com/watch?v=" + e.ID
		}
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			continue
		}
		thumb := e.Thumbnail
		best := 0
		for _, th := range e.Thumbnails {
			// The one closest to 360 pixels wide: sharp in the list, not huge.
			if th.URL == "" {
				continue
			}
			d := th.Width - 360
			if d < 0 {
				d = -d
			}
			if thumb == "" || best == 0 || d < best {
				thumb, best = th.URL, d+1
			}
		}
		list = append(list, Found{URL: u, Title: firstOf(strings.TrimSpace(e.Title), "Video"), Uploader: firstOf(e.Uploader, e.Channel),
			Thumb: thumb, Duration: e.Duration, Views: e.Views, Live: e.LiveStatus == "is_live"})
	}
	return list, nil
}
