package testpage

import (
	"bufio"
	"fmt"
	"math/rand"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A tiny fake FTP server for the tests:
//
//	/pub/<bytes>/<name>      anyone ("anonymous") may read it
//	/private/<bytes>/<name>  only user "tea" with password "leaf"
//
// The bytes of a file depend only on its size (like the fake website). It
// supports what SwiftGet uses: USER, PASS, TYPE, SIZE, REST, EPSV, PASV, RETR,
// QUIT. Rate (bytes a second per connection, 0 = full speed) slows it down.

// FTPUser and FTPPass open /private/.
const FTPUser, FTPPass = "tea", "leaf"

var (
	ftpMu    sync.Mutex
	ftpFiles = map[int64][]byte{}
)

// FTPData is the content of a fake FTP file of n bytes.
func FTPData(n int64) []byte {
	ftpMu.Lock()
	defer ftpMu.Unlock()
	if b, ok := ftpFiles[n]; ok {
		return b
	}
	b := make([]byte, n)
	rand.New(rand.NewSource(n + 7)).Read(b)
	ftpFiles[n] = b
	return b
}

// ServeFTP listens on addr ("127.0.0.1:0" for any port) and returns the
// address it got. Close the listener to stop it.
func ServeFTP(addr string, rate int) (net.Listener, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go ftpSession(c, rate)
		}
	}()
	return l, nil
}

func ftpSession(c net.Conn, rate int) {
	defer c.Close()
	r := bufio.NewReader(c)
	say := func(f string, a ...any) { fmt.Fprintf(c, f+"\r\n", a...) }
	say("220 Tea FTP ready")
	user, in := "", false
	var rest int64
	var pasv net.Listener
	defer func() {
		if pasv != nil {
			pasv.Close()
		}
	}()
	// private files answer "530 not logged in" to anyone but tea (like many servers).
	locked := func(p string) bool { return strings.HasPrefix(p, "/private/") && user != FTPUser }
	file := func(p string) ([]byte, bool) {
		parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
		if len(parts) != 3 || (parts[0] != "pub" && parts[0] != "private") {
			return nil, false
		}
		if parts[0] == "private" && user != FTPUser {
			return nil, false
		}
		n, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || n < 0 || n > 64<<20 {
			return nil, false
		}
		return FTPData(n), true
	}
	for {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Minute))
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		switch strings.ToUpper(cmd) {
		case "USER":
			user, in = arg, false
			say("331 Password please")
		case "PASS":
			if user == "anonymous" || (user == FTPUser && arg == FTPPass) {
				in = true
				say("230 Welcome")
			} else {
				say("530 Login incorrect")
			}
		case "QUIT":
			say("221 Bye")
			return
		default:
			if !in {
				say("530 Please log in")
				continue
			}
			switch strings.ToUpper(cmd) {
			case "TYPE":
				say("200 Type set")
			case "SIZE":
				if locked(arg) {
					say("530 Not logged in")
				} else if b, ok := file(arg); ok {
					say("213 %d", len(b))
				} else {
					say("550 No such file")
				}
			case "REST":
				rest, _ = strconv.ParseInt(arg, 10, 64)
				say("350 Restarting at %d", rest)
			case "EPSV", "PASV":
				if pasv != nil {
					pasv.Close()
				}
				pasv, err = net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					say("425 No data connection")
					continue
				}
				port := pasv.Addr().(*net.TCPAddr).Port
				if strings.ToUpper(cmd) == "EPSV" {
					say("229 Entering Extended Passive Mode (|||%d|)", port)
				} else {
					say("227 Entering Passive Mode (127,0,0,1,%d,%d)", port/256, port%256)
				}
			case "RETR":
				if locked(arg) {
					say("530 Not logged in")
					continue
				}
				b, ok := file(arg)
				if !ok {
					say("550 No such file")
					continue
				}
				if pasv == nil {
					say("425 Use PASV first")
					continue
				}
				_ = pasv.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second))
				dc, err := pasv.Accept()
				pasv.Close()
				pasv = nil
				if err != nil {
					say("425 No data connection")
					continue
				}
				say("150 Sending")
				if rest > int64(len(b)) {
					rest = int64(len(b))
				}
				sendSlow(dc, b[rest:], rate)
				dc.Close()
				rest = 0
				say("226 Done")
			default:
				say("502 Not here")
			}
		}
	}
}

func sendSlow(c net.Conn, b []byte, rate int) {
	step := 32 << 10
	for len(b) > 0 {
		n := step
		if n > len(b) {
			n = len(b)
		}
		if _, err := c.Write(b[:n]); err != nil {
			return
		}
		b = b[n:]
		if rate > 0 {
			time.Sleep(time.Duration(float64(n) / float64(rate) * float64(time.Second)))
		}
	}
}
