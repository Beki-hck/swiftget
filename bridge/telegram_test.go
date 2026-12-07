package bridge

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"swiftget/internal/testpage"
)

const tgGood = testpage.TelegramKey

// The Telegram bot: a key is checked, only the chat with the pairing code is
// obeyed, links are added, List/Finished/When done work, a finished file is
// sent, guessing the code throws it away, and it all comes back after a restart.
func TestTelegramBot(t *testing.T) {
	data := bytes.Repeat([]byte("telegram-"), 30000)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer site.Close()
	fake := &testpage.Telegram{}
	tg := httptest.NewServer(fake)
	defer tg.Close()
	oldAPI, oldWait := TelegramAPI, TelegramWait
	TelegramAPI, TelegramWait = tg.URL, time.Second
	defer func() { TelegramAPI, TelegramWait = oldAPI, oldWait }()
	a, m := newTestApp(t)

	if _, err := a.SetTelegramKey("hello"); err == nil || !strings.Contains(err.Error(), "not a bot key") {
		t.Fatalf("a wrong-looking key: %v", err)
	}
	if _, err := a.SetTelegramKey("123456789:AAHwrongwrongwrongwrongwrongwrongwrong"); err == nil || !strings.Contains(err.Error(), "does not know") {
		t.Fatalf("an unknown key: %v", err)
	}
	info, err := a.SetTelegramKey(" " + tgGood + " ")
	if err != nil || !info.On || info.Bot != "TeaBot" || info.Paired || len(info.Code) != 6 {
		t.Fatalf("good key: %+v %v", info, err)
	}
	defer a.StopTelegram()
	raw, _ := os.ReadFile(a.tgPath())
	if bytes.Contains(raw, []byte("AAHtea")) {
		t.Fatal("the bot key must be locked on disk, not plain")
	}
	waitMsg := func(chat int64, want string) string {
		t.Helper()
		var got string
		waitTrue(t, "message with "+want, func() bool { got, _ = fake.LastTo(chat); return strings.Contains(got, want) })
		return got
	}
	// A stranger without the code gets only the "send the code" line.
	fake.Say(99, "stranger", "/start")
	waitMsg(99, "pairing code")
	fake.Say(42, "tester", "/start "+info.Code)
	waitMsg(42, "Paired with SwiftGet")
	if i := a.TelegramInfo(); !i.Paired || i.Chat != "@tester" || i.Code != "" {
		t.Fatalf("after pairing: %+v", i)
	}
	fake.Say(99, "stranger", info.Code)
	waitMsg(99, "only answers its owner")
	fake.Say(99, "stranger", site.URL+"/sneaky.bin")
	time.Sleep(300 * time.Millisecond)
	if len(m.Snapshot().Downloads) != 0 {
		t.Fatal("a stranger added a download")
	}
	// A link from the owner is downloaded (never waits for the Save file question).
	fake.Say(42, "tester", site.URL+"/from-telegram.bin")
	waitMsg(42, "Added 1 download")
	var id string
	waitTrue(t, "in the list", func() bool {
		for _, v := range m.Snapshot().Downloads {
			id = v.ID
		}
		return id != ""
	})
	if _, ok := m.Wait(id, 20*time.Second); !ok {
		t.Fatal("not finished")
	}
	TellAway(a, "Downloaded: from-telegram.bin")
	waitMsg(42, "Downloaded: from-telegram.bin")
	fake.Say(42, "tester", "List")
	waitMsg(42, "Speed:")
	// Finished: a button sends the file into the chat.
	fake.Say(42, "tester", "Finished")
	waitMsg(42, "from-telegram.bin")
	_, keys := fake.LastTo(42)
	if kb, _ := json.Marshal(keys); !strings.Contains(string(kb), "f:"+id) {
		t.Fatalf("no Send button: %s", kb)
	}
	fake.Press(42, "f:"+id)
	waitTrue(t, "file sent", func() bool {
		return bytes.Equal(fake.Doc("from-telegram.bin"), data)
	})
	// When done, from Telegram.
	var told string
	OnWhenDone = func(k string) { told = k }
	defer func() { OnWhenDone = nil }()
	fake.Press(42, "w:shutdown")
	waitMsg(42, "shut down the computer")
	if a.WhenDoneNow() != "shutdown" || told != "shutdown" {
		t.Fatalf("when done %q %q", a.WhenDoneNow(), told)
	}
	fake.Press(99, "w:none") // a stranger's button does nothing
	time.Sleep(300 * time.Millisecond)
	if a.WhenDoneNow() != "shutdown" {
		t.Fatal("a stranger changed When done")
	}
	fake.Press(42, "w:none")
	waitTrue(t, "when done off", func() bool { return a.WhenDoneNow() == "none" })
	// Pause and resume with the list's buttons.
	fake.Press(42, "pa")
	waitTrue(t, "answered", func() bool {
		return fake.LastAnswer() == "Paused everything."
	})
	// Guessing the code: after 5 wrong tries the code is thrown away.
	info = a.UnpairTelegram()
	code := info.Code
	for i := 0; i < 5; i++ {
		fake.Say(77, "guesser", "000000")
	}
	waitTrue(t, "code thrown away", func() bool { return a.TelegramInfo().Code == "" })
	fake.Say(77, "guesser", code)
	time.Sleep(300 * time.Millisecond)
	if a.TelegramInfo().Paired {
		t.Fatal("paired with a thrown-away code")
	}
	info = a.NewTelegramCode()
	fake.Say(42, "tester", info.Code)
	waitTrue(t, "paired again", func() bool { return a.TelegramInfo().Paired })
	// After a restart the bot comes back, still paired, still the key.
	a.tg().stopLoop()
	b := New(m)
	ResumeTelegram(b)
	defer b.StopTelegram()
	if i := b.TelegramInfo(); !i.On || !i.Paired || i.Bot != "TeaBot" {
		t.Fatalf("after a restart: %+v", i)
	}
	fake.Say(42, "tester", "help")
	waitMsg(42, "Send me:")
	// Stop forgets the key.
	b.StopTelegram()
	if _, err := os.Stat(a.tgPath()); !os.IsNotExist(err) {
		t.Fatal("Stop must delete the saved key")
	}
}
