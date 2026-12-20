//go:build windows || (cgo && (darwin || linux || freebsd || openbsd))

package publisheraccess

import "github.com/go-piv/piv-go/piv"

func Configured(card string) bool {
	key, err := piv.Open(card)
	if err != nil {
		return false
	}
	defer key.Close()
	cert, err := key.Certificate(piv.SlotSignature)
	return err == nil && cert != nil
}

func connected() bool {
	cards, err := piv.Cards()
	return err == nil && len(cards) > 0 && Configured(cards[0])
}
