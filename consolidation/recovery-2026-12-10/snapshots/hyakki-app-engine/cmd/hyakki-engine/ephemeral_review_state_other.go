//go:build !linux

package main

import (
	"errors"
	"os"
)

func openEphemeralReviewState(string) (*os.Root, string, func(), error) {
	return nil, "", nil, errors.New("sandboxed review state is unavailable on this platform")
}

func clearEphemeralReviewState(string) error {
	return errors.New("sandboxed review state is unavailable on this platform")
}
