package review

import (
	"context"
	"fmt"
	"strings"
)

// NameStatus reads project-relative changed paths without loading patches or
// invoking repository diff drivers. base may be empty for an index/worktree
// comparison. It is a single revision, never an option or a pathspec.
func (g ExecGit) NameStatus(ctx context.Context, root string, limit int64, staged bool, base string) ([]byte, error) {
	if strings.HasPrefix(base, "-") || strings.ContainsAny(base, "\x00\r\n") {
		return nil, fmt.Errorf("review: invalid comparison revision")
	}
	args := []string{"diff", "--relative", "--no-renames", "--name-status", "-z", "--no-color", "--no-ext-diff", "--no-textconv"}
	if staged {
		args = append(args, "--cached")
	}
	if base != "" {
		args = append(args, base)
	}
	args = append(args, "--", ".")
	return g.diffCapture(ctx, root, limit, false, args...)
}
