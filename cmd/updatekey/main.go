// updatekey makes the secret key that signs SwiftGet updates, and signs the
// "newest version" file with it. SwiftGet only installs an update signed by
// this key (its public half is updateKey in main.go).
//
//	go run ./cmd/updatekey new -key C:\private\swiftget-update.key
//	    makes a new key (never overwrites one) and prints the public key for main.go
//	go run ./cmd/updatekey sign -key <file> -version 0.9.1 -url https://.../SwiftGet-Setup.exe -setup build\SwiftGet-Setup.exe [-notes "..."] [-out latest.json]
//	    writes the signed "newest version" file
//
// Keep the key file secret and keep a backup copy: without it no update can
// ever be signed again, and anyone who has it can sign fake updates.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"swiftget/bridge"
)

func main() {
	if len(os.Args) < 2 {
		fail(errors.New("say what to do: new or sign (see the top of cmd/updatekey/main.go)"))
	}
	var err error
	switch os.Args[1] {
	case "new":
		err = newKey(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	default:
		err = errors.New("unknown: " + os.Args[1] + " (use new or sign)")
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "updatekey:", err)
	os.Exit(1)
}

func newKey(args []string) error {
	fs := flag.NewFlagSet("new", flag.ExitOnError)
	keyFile := fs.String("key", "", "where to write the secret key")
	_ = fs.Parse(args)
	if *keyFile == "" {
		return errors.New("-key is needed")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(*keyFile), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(*keyFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("could not make the key file (is there one already? it is never overwritten): %w", err)
	}
	if _, err := f.WriteString(hex.EncodeToString(priv.Seed()) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Println("Secret key written to", *keyFile, "(keep it secret, keep a backup).")
	fmt.Println("Public key for main.go (updateKey):", hex.EncodeToString(pub))
	return nil
}

// ReadKey reads a key file written by "new".
func ReadKey(file string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("this is not a SwiftGet update key file")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func sign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyFile := fs.String("key", "", "the secret key file")
	version := fs.String("version", "", "the new version, like 0.9.1")
	url := fs.String("url", "", "https link of the new SwiftGet-Setup.exe")
	setup := fs.String("setup", "", "the same SwiftGet-Setup.exe on this computer (for its fingerprint)")
	notes := fs.String("notes", "", "what is new, in plain words")
	out := fs.String("out", "latest.json", "where to write the signed file")
	_ = fs.Parse(args)
	if *keyFile == "" || *version == "" || *url == "" || *setup == "" {
		return errors.New("-key, -version, -url and -setup are all needed")
	}
	if !strings.HasPrefix(*url, "https://") {
		return errors.New("-url must start with https://")
	}
	key, err := ReadKey(*keyFile)
	if err != nil {
		return err
	}
	f, err := os.Open(*setup)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return err
	}
	r := bridge.SignRelease(bridge.Release{Version: *version, URL: *url, SHA256: hex.EncodeToString(h.Sum(nil)), Notes: *notes}, key)
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Println("Signed", *out, "for version", *version)
	return nil
}
