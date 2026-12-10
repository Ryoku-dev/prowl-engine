//go:build linux

package review

import (
	"fmt"
	"os"
	"path/filepath"
)

func pinnedGitDirectory(root *os.File) (string, error) {
	path := filepath.Join("/proc", fmt.Sprint(os.Getpid()), "fd", fmt.Sprint(root.Fd()))
	info, err := root.Stat()
	if err != nil {
		return "", err
	}
	target, err := os.Stat(path)
	if err != nil || !info.IsDir() || !os.SameFile(info, target) {
		return "", fmt.Errorf("review: pinned workspace unavailable")
	}
	return path, nil
}
