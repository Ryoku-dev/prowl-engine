package application

import (
	"context"
	"path/filepath"
)

// ResolvePath makes a caller path absolute without discovering or opening a
// workspace. Relative paths honor WithRoot, including unattached roots and
// destinations that do not exist yet. Containment and symlink validation remain
// the responsibility of the operation using the path.
func ResolvePath(ctx context.Context, path string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	if root, ok := ctx.Value(rootKey{}).(string); ok && root != "" {
		path = filepath.Join(root, path)
	}
	return filepath.Abs(path)
}
