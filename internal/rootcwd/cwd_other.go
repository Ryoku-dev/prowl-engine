//go:build !linux

package rootcwd

import (
	"errors"
	"os"
	"os/exec"
)

func Bind(cmd *exec.Cmd, root *os.Root, fallback string, required bool) (func(), error) {
	if required {
		return nil, errors.New("pinned git working directory is unavailable on this platform")
	}
	cmd.Dir = fallback
	return func() {}, nil
}
