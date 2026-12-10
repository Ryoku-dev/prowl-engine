//go:build unix

package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func directoryIdentity(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", path)
	}
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("directory:%d:%d", stat.Dev, stat.Ino), nil
}

func mountRoot(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return true
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return true
	}
	return info.Sys().(*syscall.Stat_t).Dev != parent.Sys().(*syscall.Stat_t).Dev
}

func platformFileIdentity(_ string, info os.FileInfo) (string, error) {
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("file:%d:%d", stat.Dev, stat.Ino), nil
}
