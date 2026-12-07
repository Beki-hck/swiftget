package bridge

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
)

// Things that help when you are away from home: the computer stays awake
// while downloads run, and the Telegram bot can open a web page (or just
// Chrome, which game parts need) on the computer.

const (
	esContinuous     = 0x80000000
	esSystemRequired = 0x00000001
)

var (
	pSetThreadExecutionState = syscall.NewLazyDLL("kernel32.dll").NewProc("SetThreadExecutionState")
	awakeOnce                sync.Once
	awakeCh                  chan bool
)

// KeepAwake asks Windows not to go to sleep while on is true (the screen may
// still turn off and lock; downloads go on behind the lock screen). The tests
// swap it.
var KeepAwake = keepAwake

// keepAwake: Windows ties the request to the thread that made it, so one
// goroutine locked to one thread makes every request.
func keepAwake(on bool) {
	awakeOnce.Do(func() {
		awakeCh = make(chan bool)
		go func() {
			runtime.LockOSThread()
			for on := range awakeCh {
				flags := uintptr(esContinuous)
				if on {
					flags |= esSystemRequired
				}
				_, _, _ = pSetThreadExecutionState.Call(flags)
			}
		}()
	})
	awakeCh <- on
}

// OpenOnPC opens a web page in Chrome on this computer; "" opens just
// Chrome (game parts wait for Chrome with SwiftGet's extension). The tests
// swap it.
var OpenOnPC = openOnPC

func openOnPC(link string) error {
	if link != "" && !webLink(link) {
		return errors.New("Only web links (http:// or https://) can be opened on the computer.")
	}
	if exe := chromeExe(); exe != "" {
		args := []string{}
		if link != "" {
			args = append(args, link)
		}
		return exec.Command(exe, args...).Start()
	}
	if link == "" {
		return errors.New("Chrome is not installed on the computer.")
	}
	// No Chrome: the computer's usual browser.
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", link).Start()
}

// webLink is one http(s) link with nothing else around it (so it can never
// be read as a Chrome switch like --something).
func webLink(s string) bool {
	l := strings.ToLower(s)
	return (strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")) && !strings.ContainsAny(s, " \t\r\n\"")
}

// chromeExe is Google Chrome (where SwiftGet's extension lives), or "".
func chromeExe() string {
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
		if d := os.Getenv(env); d != "" {
			p := filepath.Join(d, `Google\Chrome\Application\chrome.exe`)
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}
