package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"

	"swiftget/bridge"
)

// Updates only work when the feed is https and updateKey is the public half of
// the maker's secret key. sig was made with that key (cmd/updatekey sign), so a
// wrong updateKey is found here, not after people have installed it.
func TestUpdatesAreSetUpWithTheRightKey(t *testing.T) {
	if !strings.HasPrefix(updateFeed, "https://github.com/") || !strings.HasSuffix(updateFeed, "/releases/latest/download/latest.json") {
		t.Fatalf("update feed: %q", updateFeed)
	}
	key, err := hex.DecodeString(updateKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatalf("updateKey is not a public key: %v", err)
	}
	r := bridge.Release{Version: "0.0.1", URL: "https://example.com/x.exe", SHA256: "b27c5659952a3eba1cce67d1c67b88d3e32fbd5c7bdd52d5632bef1e65770050"}
	sig, _ := base64.StdEncoding.DecodeString("fh8OA4pWkhoeX2h49iK+QfrdZeY3xyIDnT77+ad9awFv1+vxj9jQo6t1rcs0Ec47qG/Io19KvsSb5N1CN2DQDA==")
	if !ed25519.Verify(key, r.SignedText(), sig) {
		t.Fatal("updateKey does not match the secret signing key")
	}
}
