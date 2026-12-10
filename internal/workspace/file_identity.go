package workspace

import (
	"os"

	"github.com/neur0map/prowl/internal/boundedio"
)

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
