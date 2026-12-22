package testpage

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TelegramKey is the only bot key the pretend Telegram knows.
const TelegramKey = "123456789:AAHteaTEAteaTEAteaTEAteaTEAteaTEA_x"

// Telegram is a pretend Telegram bot API (getMe, getUpdates, sendMessage,
// editMessageText, answerCallbackQuery, sendDocument). The tests queue
// messages with Say / Press and read what the bot sent with LastTo.
type Telegram struct {
	mu       sync.Mutex
	updates  []map[string]any
	next     int
	sent     []map[string]any
	answers  []string
	docs     map[string][]byte
	files    map[string][]byte // sent into chats (SayFile), fetched by getFile + /file/
	commands []any
	msgID    int
}

// Say queues a message from a chat.
func (f *Telegram) Say(chat int64, user, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.updates = append(f.updates, map[string]any{"update_id": f.next, "message": map[string]any{"message_id": 1000 + f.next,
		"chat": map[string]any{"id": chat, "username": user, "type": "private"}, "text": text}})
}

// Press queues a press on a button under one of the bot's messages.
func (f *Telegram) Press(chat int64, data string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.updates = append(f.updates, map[string]any{"update_id": f.next, "callback_query": map[string]any{"id": "cb" + strconv.Itoa(f.next), "data": data,
		"message": map[string]any{"message_id": 7, "chat": map[string]any{"id": chat, "type": "private"}}}})
}

// LastTo is the newest text the bot sent to a chat, and its buttons.
func (f *Telegram) LastTo(chat int64) (string, any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.sent) - 1; i >= 0; i-- {
		if c, _ := f.sent[i]["chat_id"].(float64); int64(c) == chat {
			t, _ := f.sent[i]["text"].(string)
			return t, f.sent[i]["reply_markup"]
		}
	}
	return "", nil
}

// KeysOf is the buttons under the newest message to a chat with this text in it.
func (f *Telegram) KeysOf(chat int64, text string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.sent) - 1; i >= 0; i-- {
		t, _ := f.sent[i]["text"].(string)
		if c, _ := f.sent[i]["chat_id"].(float64); int64(c) == chat && strings.Contains(t, text) {
			return f.sent[i]["reply_markup"]
		}
	}
	return nil
}

// LastAnswer is the newest little note shown after a button press.
func (f *Telegram) LastAnswer() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.answers) == 0 {
		return ""
	}
	return f.answers[len(f.answers)-1]
}

// AllTo is every text the bot sent to a chat, oldest first.
func (f *Telegram) AllTo(chat int64) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, p := range f.sent {
		if c, _ := p["chat_id"].(float64); int64(c) == chat {
			t, _ := p["text"].(string)
			out = append(out, t)
		}
	}
	return out
}

// Doc is a file the bot sent ("" = none with that name).
func (f *Telegram) Doc(name string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.docs[name]
}

// SayFile queues a file sent into a chat (like a .torrent file).
func (f *Telegram) SayFile(chat int64, name string, data []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	id := "file" + strconv.Itoa(f.next)
	if f.files == nil {
		f.files = map[string][]byte{}
	}
	f.files[id] = data
	f.updates = append(f.updates, map[string]any{"update_id": f.next, "message": map[string]any{"message_id": 1000 + f.next,
		"chat":     map[string]any{"id": chat, "type": "private"},
		"document": map[string]any{"file_id": id, "file_name": name, "file_size": len(data)}}})
}

// Commands is the "/" menu the bot set.
func (f *Telegram) Commands() []any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.commands
}

// Sent is every text the bot sent or changed, oldest first.
func (f *Telegram) Sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.sent {
		t, _ := p["text"].(string)
		out = append(out, t)
	}
	return out
}

func (f *Telegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if rest, ok := strings.CutPrefix(r.URL.Path, "/file/bot"+TelegramKey+"/"); ok {
		f.mu.Lock()
		b, found := f.files[rest]
		f.mu.Unlock()
		if !found {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
		return
	}
	tok, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/bot"), "/")
	w.Header().Set("Content-Type", "application/json")
	if tok != TelegramKey {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
		return
	}
	ok := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v}) }
	if method == "sendDocument" {
		_ = r.ParseMultipartForm(64 << 20)
		file, h, err := r.FormFile("document")
		if err == nil {
			b, _ := io.ReadAll(file)
			f.mu.Lock()
			if f.docs == nil {
				f.docs = map[string][]byte{}
			}
			f.docs[h.Filename] = b
			f.mu.Unlock()
		}
		ok(map[string]any{"message_id": 1})
		return
	}
	var p map[string]any
	_ = json.NewDecoder(r.Body).Decode(&p)
	switch method {
	case "getMe":
		ok(map[string]any{"username": "TeaBot"})
	case "setMyCommands":
		f.mu.Lock()
		f.commands, _ = p["commands"].([]any)
		f.mu.Unlock()
		ok(true)
	case "getFile":
		id, _ := p["file_id"].(string)
		ok(map[string]any{"file_id": id, "file_path": id})
	case "getUpdates":
		off, _ := p["offset"].(float64)
		wait, _ := p["timeout"].(float64)
		f.mu.Lock() // like Telegram: asking from an offset confirms (drops) the ones before it
		keep := f.updates[:0]
		for _, u := range f.updates {
			if u["update_id"].(int) >= int(off) {
				keep = append(keep, u)
			}
		}
		f.updates = keep
		f.mu.Unlock()
		end := time.Now().Add(time.Duration(wait*300) * time.Millisecond) // shorter than asked: tests are quick
		for {
			f.mu.Lock()
			out := append([]map[string]any{}, f.updates...)
			f.mu.Unlock()
			if len(out) > 0 || time.Now().After(end) {
				ok(out)
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	case "sendMessage", "editMessageText":
		f.mu.Lock()
		f.sent = append(f.sent, p)
		f.msgID++
		id := f.msgID
		f.mu.Unlock()
		ok(map[string]any{"message_id": id})
	case "answerCallbackQuery":
		f.mu.Lock()
		t, _ := p["text"].(string)
		f.answers = append(f.answers, t)
		f.mu.Unlock()
		ok(true)
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Not Found"}`))
	}
}

// FakeTelegram is the test site's pretend Telegram: /tg/bot<key>/<method>,
// plus /tg-say?chat=&user=&text=, /tg-press?chat=&data=, /tg-last?chat=
// (the newest text and its buttons, and every text so far in "all").
var FakeTelegram = &Telegram{}

func serveTelegram(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	chat, _ := strconv.ParseInt(q.Get("chat"), 10, 64)
	switch {
	case strings.HasPrefix(r.URL.Path, "/tg/"):
		r2 := r.Clone(r.Context())
		r2.URL.Path = strings.TrimPrefix(r.URL.Path, "/tg")
		FakeTelegram.ServeHTTP(w, r2)
	case r.URL.Path == "/tg-say":
		FakeTelegram.Say(chat, q.Get("user"), q.Get("text"))
	case r.URL.Path == "/tg-sayfile" && r.Method == http.MethodPost: // the body is the file
		b, _ := io.ReadAll(io.LimitReader(r.Body, 20<<20))
		FakeTelegram.SayFile(chat, q.Get("name"), b)
	case r.URL.Path == "/tg-press":
		FakeTelegram.Press(chat, q.Get("data"))
	case r.URL.Path == "/tg-last":
		t, keys := FakeTelegram.LastTo(chat)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"text": t, "keys": keys, "all": FakeTelegram.AllTo(chat)})
	default:
		return false
	}
	return true
}
