package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"swiftget/bridge"
)

// A key made with "new" signs a file that SwiftGet's check accepts, and an
// existing key is never overwritten.
func TestNewAndSign(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "keys", "update.key")
	if err := newKey([]string{"-key", key}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(key)
	if err := newKey([]string{"-key", key}); err == nil {
		t.Fatal("an existing key was overwritten")
	}
	if after, _ := os.ReadFile(key); string(after) != string(before) {
		t.Fatal("the key file changed")
	}
	setup := filepath.Join(dir, "SwiftGet-Setup.exe")
	_ = os.WriteFile(setup, []byte("pretend setup"), 0o644)
	out := filepath.Join(dir, "latest.json")
	if err := sign([]string{"-key", key, "-version", "1.2.3", "-url", "http://x/s.exe", "-setup", setup, "-out", out}); err == nil {
		t.Fatal("an http link was signed")
	}
	if err := sign([]string{"-key", key, "-version", "1.2.3", "-url", "https://example.com/s.exe", "-setup", setup, "-notes", "Faster.", "-out", out}); err != nil {
		t.Fatal(err)
	}
	var r bridge.Release
	b, _ := os.ReadFile(out)
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	priv, err := ReadKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	if r.Version != "1.2.3" || len(r.SHA256) != 64 || !strings.HasPrefix(r.URL, "https://") {
		t.Fatalf("%+v", r)
	}
	if !ed25519.Verify(pub, r.SignedText(), mustB64(t, r.Sig)) {
		t.Fatal("the signature does not check out")
	}
}

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
