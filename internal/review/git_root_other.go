//go:build !linux

package review

import (
	"errors"
	"os"
)

func pinnedGitDirectory(_ *os.File) (string, error) {
	return "", errors.New("review: pinned workspace unavailable")
}
