package rootcwd

import (
	"os"
	"os/exec"
	"strings"
)

// Bound Git commands must not inherit repository redirection or configuration
// injected through the environment from a parent process.
func clearGitEnvironment(cmd *exec.Cmd) {
	env := cmd.Env
	if env == nil {
		env = os.Environ()
	}
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		filtered = append(filtered, entry)
	}
	cmd.Env = filtered
}
