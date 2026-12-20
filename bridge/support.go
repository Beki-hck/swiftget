package bridge

import (
	"errors"
	"fmt"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

// "Support SwiftGet": the cup in the top bar opens a box with a card page and
// a crypto address. What is not set up is not shown; nothing set = no cup.

// Wallet is one address people can send crypto to.
type Wallet struct {
	Coin    string `json:"coin"`    // "USDT"
	Network string `json:"network"` // "TRON (TRC20)"
	Address string `json:"address"`
	Min     string `json:"min"` // smallest amount that arrives ("1"), or ""
}

// Filled in by main.go (and by the test harness).
var (
	SupportCard   string // the page that takes cards
	SupportWallet Wallet
)

// SupportView is what the box shows.
type SupportView struct {
	Card   string `json:"card"`
	Wallet Wallet `json:"wallet"`
	QR     string `json:"qr"`     // the code as an SVG path, one unit per square
	QRSize int    `json:"qrSize"` // squares per side
}

// Support gives the ways to support SwiftGet that are set up.
func (a *App) Support() (SupportView, error) {
	v := SupportView{Card: SupportCard}
	// Without its coin and network an address is dangerous: coins sent over the wrong network are lost.
	if w := SupportWallet; w.Address != "" && w.Coin != "" && w.Network != "" {
		// The highest error correction: the coin's sign covers the middle of the code.
		c, err := qrcode.New(w.Address, qrcode.Highest)
		if err != nil {
			return v, errors.New("SwiftGet could not make the QR code: " + err.Error())
		}
		c.DisableBorder = true // the window draws the white edge
		var b strings.Builder
		m := c.Bitmap()
		for y, row := range m {
			for x, dark := range row {
				if dark {
					fmt.Fprintf(&b, "M%d %dh1v1h-1z", x, y)
				}
			}
		}
		v.Wallet, v.QR, v.QRSize = w, b.String(), len(m)
	}
	return v, nil
}
