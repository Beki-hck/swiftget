package bridge

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"swiftget/engine"
	"swiftget/search"
	"swiftget/video"
)

// Telegram bot: SwiftGet away from home. You make your own bot with
// Telegram's @BotFather and pastes its key in Settings > Phone. SwiftGet then
// asks Telegram for new messages (it only connects out: no door is opened on
// the computer, the router needs nothing). Only the one chat that sent the
// pairing code shown in Settings is obeyed. The key is locked with Windows'
// own encryption (<data>\telegram.json) and never goes in backups.

var (
	// TelegramAPI is Telegram's address (the tests use a fake one).
	TelegramAPI = "https://api.telegram.org"
	// TelegramWait is how long one "any new messages?" question waits.
	TelegramWait = 25 * time.Second
	// TelegramFileMax is the biggest file a bot may send (Telegram's limit).
	TelegramFileMax int64 = 50 << 20
)

var tokenRe = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{30,64}$`)

// TelegramInfo is what Settings > Phone shows.
type TelegramInfo struct {
	On     bool   `json:"on"`     // a bot key is set
	Bot    string `json:"bot"`    // its user name, like MySwiftGetBot
	Paired bool   `json:"paired"` // a chat is paired
	Chat   string `json:"chat"`   // who (their Telegram name)
	Code   string `json:"code"`   // the pairing code to send to the bot
	Quiet  bool   `json:"quiet"`  // no "done" messages
	Error  string `json:"error"`  // the last problem talking to Telegram ("" = none)
}

type tgSaved struct {
	Token    []byte `json:"token"` // locked
	Bot      string `json:"bot"`
	Chat     int64  `json:"chat"`
	ChatName string `json:"chatName"`
	Quiet    bool   `json:"quiet"`
}

type tgLook struct {
	link, title     string
	playlist, live  bool
	entries         []video.Entry
	hash            string
	files           []engine.TFile
	choices         []video.Choice
	searchID        string
	searchResults   int
	created         time.Time
	torrentHasLangs bool
	want            []bool // ticks in the chat's file chooser
	page            int
	dlID            string // the chooser changes a torrent already in the list
}

type tgBot struct {
	a        *App
	mu       sync.Mutex
	token    string
	bot      string
	chat     int64
	chatName string
	quiet    bool
	code     string
	wrong    int
	lastErr  string
	cancel   context.CancelFunc
	done     chan struct{} // closed when the loop has ended
	looks    map[string]*tgLook
	next     int
	client   *http.Client
	watch    tgWatch
	openNext time.Time // "Open on PC" pressed: a link sent before this opens in Chrome instead
}

var (
	tgMu   sync.Mutex
	tgBots = map[*App]*tgBot{}
)

func (a *App) tgPath() string { return filepath.Join(a.m.DataDir(), "telegram.json") }

func (a *App) tg() *tgBot {
	tgMu.Lock()
	defer tgMu.Unlock()
	b := tgBots[a]
	if b == nil {
		b = &tgBot{a: a, looks: map[string]*tgLook{}, client: &http.Client{Timeout: TelegramWait + 20*time.Second}}
		tgBots[a] = b
	}
	return b
}

func (b *tgBot) save() {
	b.mu.Lock()
	s := tgSaved{Bot: b.bot, Chat: b.chat, ChatName: b.chatName, Quiet: b.quiet}
	tok := b.token
	b.mu.Unlock()
	if tok == "" {
		_ = os.Remove(b.a.tgPath())
		return
	}
	locked, err := engine.Protect([]byte(tok))
	if err != nil {
		return
	}
	s.Token = locked
	j, _ := json.MarshalIndent(s, "", " ")
	_ = os.WriteFile(b.a.tgPath(), j, 0o600)
}

func newCode() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(900000))
	return fmt.Sprint(100000 + n.Int64())
}

// ---- Telegram's own calls

type tgReply struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	Description string          `json:"description"`
}

func (b *tgBot) callWith(ctx context.Context, token, method string, params any, out any) error {
	body, _ := json.Marshal(params)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TelegramAPI+"/bot"+token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return b.do(b.client, req, out)
}

func (b *tgBot) do(c *http.Client, req *http.Request, out any) error {
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("SwiftGet could not reach Telegram (no internet?).")
	}
	defer resp.Body.Close()
	var r tgReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&r); err != nil {
		return errors.New("Telegram gave an answer SwiftGet does not understand.")
	}
	if !r.OK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound {
			return errors.New("Telegram does not know this bot key. Copy it again from @BotFather.")
		}
		return errors.New("Telegram said: " + r.Description)
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

func (b *tgBot) call(method string, params any, out any) error {
	b.mu.Lock()
	tok := b.token
	b.mu.Unlock()
	if tok == "" {
		return errors.New("Telegram is not set up.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return b.callWith(ctx, tok, method, params, out)
}

type tgButton struct {
	Text string `json:"text"`
	Data string `json:"callback_data"` // "url:<link>" = a button that opens a web page on the phone
}

// MarshalJSON writes a "url:" button the way Telegram wants a link button.
func (k tgButton) MarshalJSON() ([]byte, error) {
	if u, ok := strings.CutPrefix(k.Data, "url:"); ok {
		return json.Marshal(map[string]string{"text": k.Text, "url": u})
	}
	return json.Marshal(map[string]string{"text": k.Text, "callback_data": k.Data})
}

// RemoteDesktopURL is Chrome Remote Desktop, to use the computer from the
// phone when something there needs a person (a CAPTCHA).
const RemoteDesktopURL = "https://remotedesktop.google.com/access"

type tgSent struct {
	MessageID int `json:"message_id"`
}

// mainKeys are the buttons always under the chat's typing box.
var mainKeys = map[string]any{
	"keyboard": [][]map[string]string{
		{{"text": "List"}, {"text": "Finished"}},
		{{"text": "Pause all"}, {"text": "Resume all"}},
		{{"text": "When done"}, {"text": "Speed"}},
		{{"text": "Open on PC"}, {"text": "Help"}},
	},
	"resize_keyboard": true, "is_persistent": true,
}

func (b *tgBot) send(chat int64, text string, keys [][]tgButton) int {
	p := map[string]any{"chat_id": chat, "text": clip(text, 4000), "disable_web_page_preview": true}
	if keys != nil {
		p["reply_markup"] = map[string]any{"inline_keyboard": keys}
	}
	var m tgSent
	_ = b.call("sendMessage", p, &m)
	return m.MessageID
}

func (b *tgBot) sendKeys(chat int64, text string) {
	_ = b.call("sendMessage", map[string]any{"chat_id": chat, "text": text, "reply_markup": mainKeys, "disable_web_page_preview": true}, nil)
}

func (b *tgBot) edit(chat int64, msg int, text string, keys [][]tgButton) {
	p := map[string]any{"chat_id": chat, "message_id": msg, "text": clip(text, 4000), "disable_web_page_preview": true}
	if keys != nil {
		p["reply_markup"] = map[string]any{"inline_keyboard": keys}
	}
	_ = b.call("editMessageText", p, nil)
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// ---- the window's side (Settings > Phone)

// TelegramInfo says how the Telegram bot is set up.
func (a *App) TelegramInfo() TelegramInfo {
	b := a.tg()
	b.mu.Lock()
	defer b.mu.Unlock()
	return TelegramInfo{On: b.token != "", Bot: b.bot, Paired: b.chat != 0, Chat: b.chatName, Code: b.code, Quiet: b.quiet, Error: b.lastErr}
}

// SetTelegramKey checks a bot key with Telegram, keeps it (locked) and starts the bot.
func (a *App) SetTelegramKey(token string) (TelegramInfo, error) {
	token = strings.TrimSpace(token)
	if !tokenRe.MatchString(token) {
		return a.TelegramInfo(), errors.New("That is not a bot key. It looks like 123456789:AAH... (numbers, a colon, then letters). Copy it from @BotFather.")
	}
	b := a.tg()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var me struct {
		Username string `json:"username"`
	}
	if err := b.callWith(ctx, token, "getMe", map[string]any{}, &me); err != nil {
		return a.TelegramInfo(), err
	}
	b.stopLoop()
	b.mu.Lock()
	if b.token != token { // another bot: pair again
		b.chat, b.chatName = 0, ""
	}
	b.token, b.bot, b.lastErr = token, me.Username, ""
	if b.chat == 0 {
		b.code, b.wrong = newCode(), 0
	}
	b.mu.Unlock()
	b.save()
	b.startLoop()
	return a.TelegramInfo(), nil
}

// NewTelegramCode makes a new pairing code (after too many wrong tries, or to pair another phone).
func (a *App) NewTelegramCode() TelegramInfo {
	b := a.tg()
	b.mu.Lock()
	b.code, b.wrong = newCode(), 0
	b.mu.Unlock()
	return a.TelegramInfo()
}

// UnpairTelegram forgets the paired chat (the bot obeys nobody until paired again).
func (a *App) UnpairTelegram() TelegramInfo {
	b := a.tg()
	b.mu.Lock()
	b.chat, b.chatName, b.code, b.wrong = 0, "", newCode(), 0
	b.mu.Unlock()
	b.save()
	return a.TelegramInfo()
}

// SetTelegramQuiet: true = no "done" messages in Telegram.
func (a *App) SetTelegramQuiet(quiet bool) {
	b := a.tg()
	b.mu.Lock()
	b.quiet = quiet
	b.mu.Unlock()
	b.save()
}

// StopTelegram stops the bot and forgets its key.
func (a *App) StopTelegram() TelegramInfo {
	b := a.tg()
	b.stopLoop()
	b.mu.Lock()
	b.token, b.bot, b.chat, b.chatName, b.code, b.lastErr = "", "", 0, "", "", ""
	b.mu.Unlock()
	b.save()
	return a.TelegramInfo()
}

// ResumeTelegram starts the bot when SwiftGet starts (if it was set up).
func ResumeTelegram(a *App) {
	raw, err := os.ReadFile(a.tgPath())
	if err != nil {
		return
	}
	var s tgSaved
	if json.Unmarshal(raw, &s) != nil {
		return
	}
	tok, err := engine.Unprotect(s.Token)
	if err != nil || !tokenRe.Match(tok) {
		return // locked on another PC or Windows account
	}
	b := a.tg()
	b.mu.Lock()
	b.token, b.bot, b.chat, b.chatName, b.quiet = string(tok), s.Bot, s.Chat, s.ChatName, s.Quiet
	if b.chat == 0 {
		b.code = newCode()
	}
	b.mu.Unlock()
	b.startLoop()
}

// TellAway sends a "done" message to the paired Telegram chat (unless quiet).
func TellAway(a *App, msg string) {
	tgMu.Lock()
	b := tgBots[a]
	tgMu.Unlock()
	if b == nil {
		return
	}
	b.mu.Lock()
	chat, on := b.chat, b.token != "" && !b.quiet
	b.mu.Unlock()
	if on && chat != 0 {
		go b.send(chat, msg, nil)
	}
}

// ---- asking Telegram for new messages

type tgChat struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
	Type      string `json:"type"`
}

type tgMessage struct {
	MessageID int    `json:"message_id"`
	Chat      tgChat `json:"chat"`
	Text      string `json:"text"`
	Document  *struct {
		FileID   string `json:"file_id"`
		FileName string `json:"file_name"`
		FileSize int64  `json:"file_size"`
	} `json:"document"`
}

type tgCallback struct {
	ID      string     `json:"id"`
	Message *tgMessage `json:"message"`
	Data    string     `json:"data"`
}

type tgUpdate struct {
	UpdateID int         `json:"update_id"`
	Message  *tgMessage  `json:"message"`
	Callback *tgCallback `json:"callback_query"`
}

func (b *tgBot) stopLoop() {
	b.mu.Lock()
	done := b.done
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	b.mu.Unlock()
	if done != nil {
		select { // let it finish its last word with Telegram
		case <-done:
		case <-time.After(6 * time.Second):
		}
	}
}

func (b *tgBot) startLoop() {
	b.stopLoop()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	b.mu.Lock()
	b.cancel, b.done = cancel, done
	tok := b.token
	b.mu.Unlock()
	go func() {
		defer close(done)
		b.loop(ctx, tok)
	}()
}

func (b *tgBot) loop(ctx context.Context, tok string) {
	b.setCommands(ctx, tok)
	offset := 0
	wait := time.Second
	for ctx.Err() == nil {
		var ups []tgUpdate
		err := b.callWith(ctx, tok, "getUpdates", map[string]any{"offset": offset, "timeout": int(TelegramWait / time.Second),
			"allowed_updates": []string{"message", "callback_query"}}, &ups)
		if ctx.Err() != nil {
			// Tell Telegram what was already handled, so a restart does not do it twice.
			if offset > 0 {
				c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = b.callWith(c, tok, "getUpdates", map[string]any{"offset": offset, "timeout": 0, "limit": 1}, nil)
				cancel()
			}
			return
		}
		b.mu.Lock()
		if err != nil {
			b.lastErr = err.Error()
		} else {
			b.lastErr = ""
		}
		b.mu.Unlock()
		if err != nil {
			select { // no internet: try again a little later each time (up to a minute)
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			if wait < time.Minute {
				wait *= 2
			}
			continue
		}
		wait = time.Second
		for _, u := range ups {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			go b.handle(u)
		}
	}
}

func (b *tgBot) handle(u tgUpdate) {
	switch {
	case u.Message != nil:
		b.onMessage(u.Message)
	case u.Callback != nil:
		b.onButton(u.Callback)
	}
}

func chatName(c tgChat) string {
	if c.Username != "" {
		return "@" + c.Username
	}
	if c.FirstName != "" {
		return c.FirstName
	}
	return fmt.Sprint(c.ID)
}

const tgHelp = `Send me:
• a link: SwiftGet downloads it (videos and torrents ask what you want first; torrents let you tick files)
• a .torrent file: the same as a torrent link
• words: SwiftGet searches YouTube, the Internet Archive and your torrent places
Buttons: List (tap a download for its details: pause, retry, limit speed, choose files, remove), Finished (get small files here), Pause all, Resume all, When done (sleep or shut down after), Speed (a limit for everything), Open on PC (the next link you send opens in Chrome on the computer instead of downloading).
You get a message when a download is done, and when something goes wrong (a download stops, Chrome needs you).
The computer stays awake while something downloads. When it needs a person (a CAPTCHA), use Chrome Remote Desktop on your phone.
Type / to see all commands.`

func (b *tgBot) onMessage(m *tgMessage) {
	text := strings.TrimSpace(m.Text)
	b.mu.Lock()
	paired, code := b.chat, b.code
	b.mu.Unlock()
	if paired == 0 {
		if m.Chat.Type != "" && m.Chat.Type != "private" {
			return
		}
		try := strings.TrimSpace(strings.TrimPrefix(text, "/start"))
		if code != "" && len(try) == len(code) && subtle.ConstantTimeCompare([]byte(try), []byte(code)) == 1 {
			b.mu.Lock()
			b.chat, b.chatName, b.code, b.wrong = m.Chat.ID, chatName(m.Chat), "", 0
			b.mu.Unlock()
			b.save()
			host, _ := os.Hostname()
			b.sendKeys(m.Chat.ID, "Paired with SwiftGet on "+host+". Only this chat can use it.\n\n"+tgHelp)
			return
		}
		b.mu.Lock()
		if try != "" && try != "/start" && code != "" {
			b.wrong++
			if b.wrong >= 5 { // guessing: the code is thrown away; Settings makes a new one
				b.code = ""
			}
		}
		b.mu.Unlock()
		b.send(m.Chat.ID, "Send the pairing code shown in SwiftGet on your computer: Settings > Phone > Telegram.", nil)
		return
	}
	if m.Chat.ID != paired {
		b.send(m.Chat.ID, "This bot belongs to someone's own SwiftGet. It only answers its owner.", nil)
		return
	}
	if d := m.Document; d != nil {
		b.onTorrentFile(m.Chat.ID, d.FileID, d.FileName, d.FileSize)
		return
	}
	switch commandOf(text) {
	case "speed":
		t, k := b.speedText()
		b.send(m.Chat.ID, t, k)
		return
	case "start", "help":
		b.sendKeys(m.Chat.ID, tgHelp)
		return
	case "list":
		t, k := b.listText(0)
		b.send(m.Chat.ID, t, k)
		return
	case "finished":
		t, k := b.finishedText()
		b.send(m.Chat.ID, t, k)
		return
	case "pauseall":
		b.a.m.PauseAll()
		b.send(m.Chat.ID, "Paused everything.", nil)
		return
	case "resumeall":
		b.a.m.ResumeAll()
		b.send(m.Chat.ID, "Resumed everything.", nil)
		return
	case "whendone":
		b.send(m.Chat.ID, b.whenText(), whenKeys())
		return
	case "open": // "/open <link>", or the "Open on PC" button
		if link := strings.TrimSpace(strings.TrimPrefix(text, strings.Fields(text)[0])); link != "" && !strings.EqualFold(link, "on PC") {
			b.openLink(m.Chat.ID, link)
			return
		}
		b.mu.Lock()
		b.openNext = time.Now().Add(5 * time.Minute)
		b.mu.Unlock()
		b.send(m.Chat.ID, "Send the link to open in Chrome on the computer (instead of downloading it).", [][]tgButton{{{"Just open Chrome", "och"}}})
		return
	}
	b.mu.Lock()
	opening := time.Now().Before(b.openNext)
	b.openNext = time.Time{} // one link only; anything else cancels it
	b.mu.Unlock()
	if opening && isLinkText(text) {
		b.openLink(m.Chat.ID, text)
		return
	}
	switch strings.ToLower(text) {
	case "pause all":
		b.a.m.PauseAll()
		b.send(m.Chat.ID, "Paused everything.", nil)
		return
	case "resume all":
		b.a.m.ResumeAll()
		b.send(m.Chat.ID, "Resumed everything.", nil)
		return
	case "when done":
		b.send(m.Chat.ID, b.whenText(), whenKeys())
		return
	case "":
		return
	}
	if isLinkText(text) {
		b.onLink(m.Chat.ID, text)
		return
	}
	b.onSearch(m.Chat.ID, text)
}

func isLinkText(t string) bool {
	l := strings.ToLower(t)
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "ftp://") || strings.HasPrefix(l, "magnet:")
}

func (b *tgBot) keep(l *tgLook) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	id := fmt.Sprint(b.next)
	l.created = time.Now()
	b.looks[id] = l
	for k, x := range b.looks { // only the newest buttons work (a day at most)
		if len(b.looks) > 40 || time.Since(x.created) > 24*time.Hour {
			delete(b.looks, k)
		}
	}
	return id
}

func (b *tgBot) look(id string) *tgLook {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.looks[id]
}

func (b *tgBot) onLink(chat int64, text string) {
	one := !strings.Contains(text, "\n")
	switch k := linkKind(b.a, text); {
	case one && k == "torrent":
		b.torrentLook(chat, text)
	case one && k == "video":
		b.videoLook(chat, text)
	default:
		n, err := awayAdd(b.a, text)
		if err != nil {
			b.send(chat, err.Error(), nil)
			return
		}
		b.send(chat, "Added "+plural(n, "download", "downloads")+". I will tell you when it is done.", nil)
	}
}

func (b *tgBot) videoLook(chat int64, link string) {
	msg := b.send(chat, "Looking at the video…", nil)
	v, err := b.a.LookVideo(link)
	if err != nil {
		b.edit(chat, msg, err.Error(), nil)
		return
	}
	l := &tgLook{link: link, title: v.Title, playlist: v.Playlist, live: v.Live, entries: v.Entries, choices: v.Choices}
	id := b.keep(l)
	text := v.Title
	if v.Uploader != "" {
		text += "\n" + v.Uploader
	}
	var keys [][]tgButton
	switch {
	case v.Live:
		text += "\nLive now."
		keys = [][]tgButton{{{"Record (until stopped)", "v:" + id + ":live"}}}
	default:
		if v.Playlist {
			text += fmt.Sprintf("\nA playlist of %d videos (all are downloaded, numbered).", len(v.Entries))
		} else if v.Duration > 0 {
			text += "\n" + durWords(v.Duration)
		}
		text += "\nChoose a quality:"
		var row []tgButton
		for i, c := range v.Choices {
			if i >= 10 {
				break
			}
			label := c.Label
			if c.Size > 0 && !v.Playlist {
				label += " · " + sizeWords(float64(c.Size))
			}
			if c.ID == v.Default {
				label = "★ " + label
			}
			row = append(row, tgButton{label, "v:" + id + ":" + c.ID})
			if len(row) == 2 {
				keys = append(keys, row)
				row = nil
			}
		}
		if row != nil {
			keys = append(keys, row)
		}
	}
	b.edit(chat, msg, text, keys)
}

func durWords(s float64) string {
	d := time.Duration(s) * time.Second
	if d >= time.Hour {
		return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d:%02d", int(d.Minutes()), int(d.Seconds())%60)
}

func (b *tgBot) torrentLook(chat int64, link string) {
	msg := b.send(chat, "Asking for the torrent's list of files (a magnet link can take a few minutes)…", nil)
	t, err := b.a.LookTorrent(link)
	if err != nil {
		b.edit(chat, msg, err.Error(), nil)
		return
	}
	l := &tgLook{link: link, title: t.Name, hash: t.InfoHash, files: t.Files}
	n := 0
	for _, f := range t.Files {
		if !f.Pad {
			n++
		}
		if f.Lang != "" && f.Lang != "english" {
			l.torrentHasLangs = true
		}
	}
	id := b.keep(l)
	text := fmt.Sprintf("%s\n%s · %s", t.Name, plural(n, "file", "files"), sizeWords(float64(t.Size)))
	keys := [][]tgButton{{{"Download all", "t:" + id + ":all"}}}
	if l.torrentHasLangs {
		var en int64
		for _, f := range t.Files {
			if !f.Pad && (f.Lang == "" || f.Lang == "english") {
				en += f.Size
			}
		}
		keys = append(keys, []tgButton{{"Only English · " + sizeWords(float64(en)), "t:" + id + ":en"}})
	}
	keys = append(keys, []tgButton{{"Choose files here", "tch:" + id}}, []tgButton{{"Choose the files on the computer", "t:" + id + ":pc"}})
	b.edit(chat, msg, text, keys)
}

func (b *tgBot) onSearch(chat int64, words string) {
	if len([]rune(words)) > 200 {
		b.send(chat, "That is too long to search for. Send a few words, or a link.", nil)
		return
	}
	msg := b.send(chat, "Searching for \""+words+"\"…", nil)
	sid, err := b.a.StartSearch(words, "all")
	if err != nil {
		b.edit(chat, msg, err.Error(), nil)
		return
	}
	var st search.State
	end := time.Now().Add(SearchTelegramWait)
	for time.Now().Before(end) {
		st, err = b.a.SearchStatus(sid)
		if err != nil || st.Done {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		b.edit(chat, msg, err.Error(), nil)
		return
	}
	if len(st.Results) == 0 {
		b.edit(chat, msg, "Nothing found for \""+words+"\". Try other words.", nil)
		return
	}
	l := &tgLook{searchID: sid, searchResults: len(st.Results)}
	id := b.keep(l)
	var sb strings.Builder
	fmt.Fprintf(&sb, "Found for \"%s\":\n", words)
	var keys [][]tgButton
	var row []tgButton
	for i, x := range st.Results {
		if i >= 8 {
			break
		}
		bits := []string{}
		if x.Kind == search.KindVideo {
			bits = append(bits, "video")
			if x.Duration > 0 {
				bits = append(bits, durWords(x.Duration))
			}
		} else {
			bits = append(bits, "torrent")
			if x.Size > 0 {
				bits = append(bits, sizeWords(float64(x.Size)))
			}
			if x.Seeds >= 0 {
				bits = append(bits, fmt.Sprintf("%d sharing", x.Seeds))
			}
		}
		bits = append(bits, x.From)
		fmt.Fprintf(&sb, "\n%d. %s\n    %s", i+1, clip(x.Title, 90), strings.Join(bits, " · "))
		row = append(row, tgButton{fmt.Sprint(i + 1), fmt.Sprintf("s:%s:%d", id, i)})
		if len(row) == 4 {
			keys = append(keys, row)
			row = nil
		}
	}
	if row != nil {
		keys = append(keys, row)
	}
	sb.WriteString("\n\nPress a number to download it.")
	b.edit(chat, msg, sb.String(), keys)
}

// SearchTelegramWait is how long the bot waits for search results.
var SearchTelegramWait = 30 * time.Second

// ---- lists

// tgListPage is how many downloads one page of the bot's List shows.
const tgListPage = 12

// listText is one page of the List (newest first, finished ones left out);
// "◂ Back" / "More ▸" step through the rest (57 game parts = 5 pages).
func (b *tgBot) listText(page int) (string, [][]tgButton) {
	s := b.a.m.Snapshot()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Speed: %s/s · %d downloading", sizeWords(s.TotalSpeed), s.Running)
	if w := b.a.WhenDoneNow(); w != "none" {
		sb.WriteString("\nWhen everything is done: " + strings.ToLower(WhenWords[w]))
	}
	var open []engine.View
	for i := len(s.Downloads) - 1; i >= 0; i-- {
		if v := s.Downloads[i]; v.Status != engine.StatusDone {
			open = append(open, v)
		}
	}
	n := len(open)
	pages := max(1, (n+tgListPage-1)/tgListPage)
	page = min(max(page, 0), pages-1)
	from, to := page*tgListPage, min(n, (page+1)*tgListPage)
	var keys [][]tgButton
	for _, v := range open[from:to] {
		fmt.Fprintf(&sb, "\n\n%s\n    %s", viewName(v), statusWords(v))
		keys = append(keys, []tgButton{{stateMark(v) + " " + clipName(viewName(v), 34), "d:" + v.ID}})
	}
	switch {
	case n == 0:
		sb.WriteString("\n\nNothing is downloading. Send me a link.")
	case pages > 1:
		fmt.Fprintf(&sb, "\n\nShowing %d–%d of %d. Tap a download for its details.", from+1, to, n)
	default:
		sb.WriteString("\n\nTap a download for its details.")
	}
	if pages > 1 {
		var nav []tgButton
		if page > 0 {
			nav = append(nav, tgButton{"◂ Back", "l:" + strconv.Itoa(page-1)})
		}
		nav = append(nav, tgButton{fmt.Sprintf("Page %d of %d", page+1, pages), "l:" + strconv.Itoa(page)})
		if page < pages-1 {
			nav = append(nav, tgButton{"More ▸", "l:" + strconv.Itoa(page+1)})
		}
		keys = append(keys, nav)
	}
	keys = append(keys, []tgButton{{"Pause all", "pa"}, {"Resume all", "ra"}, {"Refresh", "l:" + strconv.Itoa(page)}})
	return sb.String(), keys
}

func (b *tgBot) finishedText() (string, [][]tgButton) {
	s := b.a.m.Snapshot()
	var sb strings.Builder
	sb.WriteString("Finished lately:")
	var keys [][]tgButton
	n := 0
	for i := len(s.Downloads) - 1; i >= 0 && n < 8; i-- {
		v := s.Downloads[i]
		if v.Status != engine.StatusDone {
			continue
		}
		n++
		line := fmt.Sprintf("\n\n%s\n    %s", clipName(viewName(v), 70), statusWords(v))
		if _, size, err := b.a.awayFile(v.ID); err == nil && size <= TelegramFileMax {
			keys = append(keys, []tgButton{{"Send " + clipName(viewName(v), 30), "f:" + v.ID}})
		} else if err == nil {
			line += " · too big for Telegram (over 50 MB): use the phone page at home"
		}
		sb.WriteString(line)
	}
	if n == 0 {
		return "Nothing has finished yet.", nil
	}
	return sb.String(), keys
}

func (b *tgBot) whenText() string {
	return "When every download is finished (now: " + strings.ToLower(WhenWords[b.a.WhenDoneNow()]) + "):"
}

func whenKeys() [][]tgButton {
	return [][]tgButton{{{"Do nothing", "w:none"}, {"Sleep", "w:sleep"}}, {{"Shut down", "w:shutdown"}, {"Close SwiftGet", "w:close"}}}
}

// ---- buttons under messages

func (b *tgBot) answer(c *tgCallback, text string) {
	_ = b.call("answerCallbackQuery", map[string]any{"callback_query_id": c.ID, "text": clip(text, 190)}, nil)
}

func (b *tgBot) onButton(c *tgCallback) {
	b.mu.Lock()
	paired := b.chat
	b.mu.Unlock()
	if c.Message == nil || paired == 0 || c.Message.Chat.ID != paired {
		b.answer(c, "This bot only answers its owner.")
		return
	}
	chat, msg := c.Message.Chat.ID, c.Message.MessageID
	parts := strings.Split(c.Data, ":")
	page := 0 // the List's page ("l:<page>")
	if parts[0] == "l" && len(parts) > 1 {
		page, _ = strconv.Atoi(parts[1])
	}
	refresh := func(note string) {
		b.answer(c, note)
		t, k := b.listText(page)
		b.edit(chat, msg, t, k)
	}
	switch parts[0] {
	case "l":
		refresh("")
	case "pa":
		b.a.m.PauseAll()
		refresh("Paused everything.")
	case "ra":
		b.a.m.ResumeAll()
		refresh("Resumed everything.")
	case "p", "r":
		if len(parts) != 2 {
			return
		}
		if _, ok := b.a.m.Get(parts[1]); !ok {
			refresh("It is not in the list any more.")
			return
		}
		if parts[0] == "p" {
			b.a.m.Pause(parts[1])
			refresh("Paused.")
		} else {
			b.a.m.Resume(parts[1])
			refresh("Resumed.")
		}
	case "w":
		if len(parts) != 2 || whenDoneAway(b.a, parts[1]) != nil {
			b.answer(c, "")
			return
		}
		b.answer(c, "OK")
		if parts[1] == "none" {
			b.edit(chat, msg, "When done: do nothing.", nil)
		} else {
			b.edit(chat, msg, "When everything is done: "+strings.ToLower(WhenWords[parts[1]])+". The computer waits one minute first (it can be cancelled there).", nil)
		}
	case "f":
		if len(parts) != 2 {
			return
		}
		b.answer(c, "Sending…")
		b.sendFile(chat, parts[1])
	case "v":
		l := b.look(parts[1])
		if len(parts) != 3 || l == nil {
			b.answer(c, "This button is too old. Send the link again.")
			return
		}
		q := parts[2]
		req := VideoRequest{Link: l.link, Title: l.title, Quality: q, Playlist: l.playlist, Entries: l.entries}
		if q == "live" {
			req.Quality, req.Live = "best", true
		}
		n, err := b.a.AddVideo(req)
		if err != nil {
			b.answer(c, "")
			b.send(chat, err.Error(), nil)
			return
		}
		b.answer(c, "Added.")
		what := "Added " + plural(n, "video", "videos") + ": " + l.title + ". I will tell you when it is done."
		if req.Live {
			what = "Recording " + l.title + ". Stop it from the List (Pause)."
		}
		b.edit(chat, msg, what, nil)
	case "t":
		l := b.look(parts[1])
		if len(parts) != 3 || l == nil {
			b.answer(c, "This button is too old. Send the link again.")
			return
		}
		if parts[2] == "pc" {
			showTorrentBox(b.a, "saved:"+l.hash)
			b.answer(c, "")
			b.edit(chat, msg, l.title+"\nThe list of files is open in SwiftGet on the computer.", nil)
			return
		}
		want := make([]bool, len(l.files))
		for i, f := range l.files {
			want[i] = !f.Pad && (parts[2] == "all" || f.Lang == "" || f.Lang == "english")
		}
		if _, err := b.a.AddTorrent(TorrentAdd{InfoHash: l.hash, Want: want}); err != nil {
			b.answer(c, "")
			b.send(chat, err.Error(), nil)
			return
		}
		b.answer(c, "Added.")
		b.edit(chat, msg, "Downloading the torrent "+l.title+". I will tell you when it is done.", nil)
	case "s":
		l := b.look(parts[1])
		var i int
		if len(parts) != 3 || l == nil || l.searchID == "" {
			b.answer(c, "This button is too old. Search again.")
			return
		}
		if _, err := fmt.Sscan(parts[2], &i); err != nil {
			return
		}
		link, err := b.a.SearchPick(l.searchID, i)
		if err != nil {
			b.answer(c, "")
			b.send(chat, err.Error(), nil)
			return
		}
		b.answer(c, "")
		if strings.HasPrefix(link, "saved:") || linkKind(b.a, link) == "torrent" {
			b.torrentLook(chat, link)
		} else {
			b.videoLook(chat, link)
		}
	default:
		if !b.onMore(c, chat, msg, parts) {
			b.answer(c, "")
		}
	}
}

// sendFile sends a finished file into the chat (Telegram takes up to 50 MB from a bot).
func (b *tgBot) sendFile(chat int64, id string) {
	path, size, err := b.a.awayFile(id)
	if err != nil {
		b.send(chat, err.Error(), nil)
		return
	}
	if size > TelegramFileMax {
		b.send(chat, "This file is too big for Telegram (over 50 MB). Get it with the phone page when you are home.", nil)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		b.send(chat, "The file is not on the computer any more.", nil)
		return
	}
	defer f.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		_ = mw.WriteField("chat_id", fmt.Sprint(chat))
		part, err := mw.CreateFormFile("document", filepath.Base(path))
		if err == nil {
			_, err = io.Copy(part, f)
		}
		if err == nil {
			err = mw.Close()
		}
		pw.CloseWithError(err)
	}()
	b.mu.Lock()
	tok := b.token
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TelegramAPI+"/bot"+tok+"/sendDocument", pr)
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if err := b.do(&http.Client{}, req, nil); err != nil { // no short time limit: a big file on a slow line takes a while
		b.send(chat, "Could not send the file: "+err.Error(), nil)
	}
}
