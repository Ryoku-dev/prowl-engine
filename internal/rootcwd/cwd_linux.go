//go:build linux

package rootcwd

import (
	"fmt"
	"os"
	"os/exec"
)

// Bind keeps dir open through process startup, so chdir resolves the pinned directory.
func Bind(cmd *exec.Cmd, root *os.Root, fallback string, required bool) (func(), error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	if required {
		repo, err := enclosingRepository(dir)
		if err != nil {
			dir.Close()
			return nil, err
		}
		clearGitEnvironment(cmd)
		fd := 3 + len(cmd.ExtraFiles)
		cmd.ExtraFiles = append(cmd.ExtraFiles, repo)
		cmd.Args = append([]string{cmd.Args[0], fmt.Sprintf("--work-tree=/proc/self/fd/%d", fd), "-c", "core.fsmonitor=false"}, cmd.Args[1:]...)
		cmd.Dir = fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
		return func() { _ = dir.Close(); _ = repo.Close() }, nil
	}
	cmd.Dir = fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
	return func() { _ = dir.Close() }, nil
}

// enclosingRepository traverses physical parents from the pinned directory,
// never re-opening the user-supplied project pathname.
func enclosingRepository(dir *os.File) (*os.File, error) {
	current, err := os.Open(fmt.Sprintf("/proc/self/fd/%d", dir.Fd()))
	if err != nil {
		return nil, err
	}
	for {
		path := fmt.Sprintf("/proc/self/fd/%d", current.Fd())
		if _, err := os.Lstat(path + "/.git"); err == nil {
			return current, nil
		} else if !os.IsNotExist(err) {
			current.Close()
			return nil, err
		}
		parent, err := os.Open(path + "/..")
		if err != nil {
			current.Close()
			return nil, err
		}
		a, errA := current.Stat()
		b, errB := parent.Stat()
		if errA != nil || errB != nil {
			current.Close()
			parent.Close()
			return nil, fmt.Errorf("cannot inspect repository ancestry")
		}
		if os.SameFile(a, b) {
			current.Close()
			parent.Close()
			return nil, fmt.Errorf("not a git repository")
		}
		current.Close()
		current = parent
	}
}
