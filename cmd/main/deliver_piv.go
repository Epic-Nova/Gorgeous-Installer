//go:build windows || (cgo && (darwin || linux || freebsd || openbsd))

package main

import (
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"

	"github.com/go-piv/piv-go/piv"
	"golang.org/x/term"
)

const deliveryPIVAvailable = true

func signDeliveryChallenge(challenge string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return "", errors.New("publisher PIN requires an interactive terminal")
	}
	cards, err := piv.Cards()
	if err != nil {
		return "", fmt.Errorf("read PIV cards: %w", err)
	}
	if len(cards) == 0 {
		return "", errors.New("no publisher PIV card detected")
	}
	key, err := piv.Open(cards[0])
	if err != nil {
		return "", fmt.Errorf("open PIV card: %w", err)
	}
	defer key.Close()
	cert, err := key.Certificate(piv.SlotSignature)
	if err != nil {
		return "", fmt.Errorf("read PIV signature certificate in slot 9C: %w", err)
	}
	fmt.Fprint(os.Stderr, "Publisher PIV PIN (hidden): ")
	pin, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	defer clear(pin)
	if err != nil {
		return "", errors.New("could not read hidden PIN")
	}
	if len(pin) == 0 {
		return "", errors.New("signature cancelled")
	}
	private, err := key.PrivateKey(piv.SlotSignature, cert.PublicKey, piv.KeyAuth{PIN: string(pin)})
	if err != nil {
		return "", fmt.Errorf("open PIV signing key: %w", err)
	}
	signer, ok := private.(crypto.Signer)
	if !ok {
		return "", errors.New("slot 9C cannot sign the release")
	}
	sum := sha256.Sum256([]byte(challenge))
	fmt.Fprintln(os.Stderr, "Touch your publisher key to authorize this delivery.")
	signature, err := signer.Sign(rand.Reader, sum[:], crypto.SHA256)
	if err != nil {
		return "", fmt.Errorf("sign release with PIV: %w", err)
	}
	return base64.StdEncoding.EncodeToString(signature), nil
}
