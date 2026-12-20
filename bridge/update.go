package bridge

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// Updates: SwiftGet looks at a small file online that says which version is
// newest and where its setup program is. When there is a newer one, the
// window offers it; "Update now" downloads the setup program, checks its
// fingerprint (SHA-256), and lets it replace SwiftGet and start it again.
//
// The file is signed with a secret key only the maker of SwiftGet has
// (cmd/updatekey). SwiftGet knows the matching public key (UpdateKey) and
// takes nothing that key did not sign, so whoever takes over the place the
// file is kept still cannot hand out a fake update. Both addresses must be
// https.

// Version is this SwiftGet's version (set by main).
var Version = "0.0.0"

// UpdateFeed is the address of the "newest version" file ("" = updates are
// not set up: the window then says so instead of offering them).
var UpdateFeed = ""

// UpdateKey is the public key updates must be signed with (nil = updates are
// not set up).
var UpdateKey ed25519.PublicKey

// Release is what the feed file says.
type Release struct {
	Version string `json:"version"`
	URL     string `json:"url"`    // the new SwiftGet-Setup.exe
	SHA256  string `json:"sha256"` // its fingerprint
	Notes   string `json:"notes"`  // what is new, in plain words
	Sig     string `json:"sig"`    // base64 ed25519 signature of SignedText()
}

// SignedText is what the signature covers: the version, where the setup
// program is and its fingerprint (the notes are only words to read).
func (r Release) SignedText() []byte {
	return []byte("SwiftGet update\n" + r.Version + "\n" + r.URL + "\n" + strings.ToLower(r.SHA256) + "\n")
}

// SignRelease signs r with the secret key (cmd/updatekey uses it).
func SignRelease(r Release, key ed25519.PrivateKey) Release {
	r.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(key, r.SignedText()))
	return r
}

// verify checks the signature and that both addresses are https.
func (r Release) verify(key ed25519.PublicKey) error {
	sig, err := base64.StdEncoding.DecodeString(r.Sig)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, r.SignedText(), sig) {
		return errors.New("The update information online is not signed by SwiftGet's maker, so it was ignored.")
	}
	if !strings.HasPrefix(r.URL, "https://") {
		return errors.New("The update information online is broken (the setup program must come over https). Try again later.")
	}
	return nil
}

// UpdateInfo is what the window shows.
type UpdateInfo struct {
	On      bool   `json:"on"` // updates are set up
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Newer   bool   `json:"newer"`
	Notes   string `json:"notes"`
}

// startSetup runs the downloaded setup program (the tests swap it).
var startSetup = func(path string, pid int) error {
	return exec.Command(path, "/update", "/wait="+strconv.Itoa(pid)).Start()
}

var updateClient = &http.Client{Timeout: 30 * time.Second}

// updatesOn: a feed and a key are both set.
func updatesOn() bool { return UpdateFeed != "" && len(UpdateKey) == ed25519.PublicKeySize }

// newer says whether version a is later than b ("0.10.0" > "0.9.2").
func newer(a, b string) bool {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func fetchRelease() (Release, error) {
	var r Release
	if !updatesOn() {
		return r, errors.New("Updates are not set up yet.")
	}
	if !strings.HasPrefix(UpdateFeed, "https://") {
		return r, errors.New("Updates are not set up right (the update address must start with https://).")
	}
	resp, err := updateClient.Get(UpdateFeed)
	if err != nil {
		return r, errors.New("Could not look for updates (no internet?).")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return r, errors.New("Could not look for updates right now. Try again later.")
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r) != nil || r.Version == "" || r.URL == "" || len(r.SHA256) != 64 {
		return r, errors.New("The update information online is broken. Try again later.")
	}
	if err := r.verify(UpdateKey); err != nil {
		return Release{}, err
	}
	return r, nil
}

// CheckUpdate looks whether a newer SwiftGet is out.
func (a *App) CheckUpdate() (UpdateInfo, error) {
	info := UpdateInfo{On: updatesOn(), Current: Version}
	if !info.On {
		return info, nil
	}
	r, err := fetchRelease()
	if err != nil {
		return info, err
	}
	info.Latest, info.Notes, info.Newer = r.Version, r.Notes, newer(r.Version, Version)
	return info, nil
}

// InstallUpdate downloads the newer setup program, checks it, starts it and
// closes SwiftGet (the setup program starts the new SwiftGet when done).
func (a *App) InstallUpdate() error {
	r, err := fetchRelease()
	if err != nil {
		return err
	}
	if !newer(r.Version, Version) {
		return errors.New("You already have the newest SwiftGet.")
	}
	dir := filepath.Join(a.m.DataDir(), "update")
	_ = os.MkdirAll(dir, 0o755)
	path := filepath.Join(dir, "SwiftGet-Setup-"+strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' || c == '.' {
			return c
		}
		return -1
	}, r.Version)+".exe")
	dl := &http.Client{Timeout: 3 * time.Hour, Transport: updateClient.Transport}
	resp, err := dl.Get(r.URL)
	if err != nil {
		return errors.New("Could not download the update (no internet?).")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return errors.New("Could not download the update right now. Try again later.")
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, 500<<20))
	f.Close()
	if err != nil {
		_ = os.Remove(path)
		return errors.New("The update download broke off. Try again.")
	}
	if !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), r.SHA256) {
		_ = os.Remove(path)
		return errors.New("The downloaded update is not the real one (its fingerprint is wrong), so it was thrown away.")
	}
	if err := startSetup(path, os.Getpid()); err != nil {
		return errors.New("Could not start the update: " + err.Error())
	}
	quit := QuitApp
	go func() { time.Sleep(300 * time.Millisecond); quit(a) }()
	return nil
}

// QuitApp closes SwiftGet for real, even when closing only hides it (set by main).
var QuitApp = func(a *App) {
	if a.ctx != nil {
		runtime.Quit(a.ctx)
	}
}

// AppVersion is this SwiftGet's version (Settings > General).
func (a *App) AppVersion() string { return Version }
