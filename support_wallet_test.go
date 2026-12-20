package main

import (
	"bytes"
	"crypto/sha256"
	"math/big"
	"strings"
	"testing"
)

// A single wrong letter would send people's money to nobody: the last four
// bytes of a Tron address are a checksum of the rest, so a typo is caught here.
func TestSupportWalletAddressHasNoTypo(t *testing.T) {
	w := supportWallet
	if w.Address == "" {
		t.Skip("no wallet set up")
	}
	if !strings.Contains(w.Network, "TRC20") {
		t.Fatalf("no check is written for %q addresses", w.Network)
	}
	if !tronOK(w.Address) {
		t.Fatalf("%s is not a correct Tron address", w.Address)
	}
	if tronOK(strings.Replace(w.Address, "h", "k", 1)) {
		t.Fatal("the check does not notice a wrong letter")
	}
}

func tronOK(addr string) bool {
	n := new(big.Int)
	for _, c := range addr {
		i := strings.IndexRune("123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz", c)
		if i < 0 {
			return false
		}
		n.Add(n.Mul(n, big.NewInt(58)), big.NewInt(int64(i)))
	}
	b := n.Bytes()
	if len(b) != 25 || b[0] != 0x41 {
		return false
	}
	first := sha256.Sum256(b[:21])
	sum := sha256.Sum256(first[:])
	return bytes.Equal(sum[:4], b[21:])
}
