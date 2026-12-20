//go:build !windows && (!cgo || (!darwin && !linux && !freebsd && !openbsd))

package main

import "errors"

const deliveryPIVAvailable = false

func signDeliveryChallenge(string) (string, error) {
	return "", errors.New("this build does not support publisher PIV cards")
}
