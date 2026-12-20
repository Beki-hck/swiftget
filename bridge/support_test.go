package bridge

import "testing"

// The cup shows only what is set up, and never an address without its network.
func TestSupportShowsOnlyWhatIsSetUp(t *testing.T) {
	card, wallet := SupportCard, SupportWallet
	defer func() { SupportCard, SupportWallet = card, wallet }()
	a := &App{}
	SupportCard, SupportWallet = "", Wallet{}
	if v, err := a.Support(); err != nil || v.Card != "" || v.QR != "" {
		t.Fatalf("nothing set up, but got %+v %v", v, err)
	}
	SupportWallet = Wallet{Coin: "USDT", Address: "Tabc"}
	if v, _ := a.Support(); v.QR != "" || v.Wallet.Address != "" {
		t.Fatal("an address without its network was shown")
	}
	SupportWallet.Network = "TRON (TRC20)"
	if v, err := a.Support(); err != nil || v.QR == "" || v.Wallet.Address != "Tabc" {
		t.Fatalf("the wallet is missing: %+v %v", v, err)
	}
}
