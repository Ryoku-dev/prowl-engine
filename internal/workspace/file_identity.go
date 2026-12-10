package workspace

import (
	"os"
	"path/filepath"

	"github.com/neur0map/prowl/internal/boundedio"
)

// ObjectIdentity returns the existing file or directory's opaque filesystem
// identity, stable across same-filesystem renames but distinct for replacements.
// It performs no writes and rejects final symlinks and special files.
func ObjectIdentity(path string) (string, error) {
	if path == "" {
		return "", os.ErrInvalid
	}
	path = filepath.Clean(path)
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", boundedio.ErrSymlink
	}
	var identity string
	switch {
	case info.IsDir():
		identity, err = directoryIdentity(path)
	case info.Mode().IsRegular():
		identity, err = fileIdentity(path)
	default:
		return "", boundedio.ErrNonRegular
	}
	if err != nil {
		return "", err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if current.Mode()&os.ModeSymlink != 0 {
		return "", boundedio.ErrSymlink
	}
	if !os.SameFile(info, current) {
		return "", boundedio.ErrChangedIdentity
	}
	return identity, nil
}

// Source receipts need an object identity, not a pathname or content hash. Unix
// stat layouts expose Dev/Ino; Windows uses the same file-index API as directory
// identity. Unsupported stat layouts fail closed rather than merge copies.
func fileIdentity(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", boundedio.ErrNonRegular
	}
	return platformFileIdentity(path, info)
}
