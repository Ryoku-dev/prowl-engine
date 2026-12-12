package gitevidence

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// blameView contains only Prowl-created metadata. Blame accumulates some local
// config keys (notably ignoreRevsFile), so command-line -c values cannot disable
// a missing or hostile filename. A private bare view avoids reading that config
// or the mutable worktree mailmap without copying or rewriting any Git objects.
type blameView struct {
	directory string
	objects   string
	shallow   string
}

func (r *Repository) openBlameView(ctx context.Context) (view blameView, err error) {
	objects, err := r.run(ctx, metadataBytes, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return view, err
	}
	shallow, err := r.run(ctx, metadataBytes, "rev-parse", "--path-format=absolute", "--git-path", "shallow")
	if err != nil {
		return view, err
	}
	view.objects = strings.TrimSuffix(string(objects), "\n")
	view.shallow = strings.TrimSuffix(string(shallow), "\n")
	if !filepath.IsAbs(view.objects) || !filepath.IsAbs(view.shallow) {
		return view, ErrUnavailable
	}
	view.directory, err = os.MkdirTemp("", "prowl-git-blame-")
	if err != nil {
		return view, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(view.directory)
		}
	}()
	for _, name := range []string{"objects", "refs"} {
		if err = os.Mkdir(filepath.Join(view.directory, name), 0o700); err != nil {
			return view, err
		}
	}
	config := "[core]\n\trepositoryFormatVersion = 0\n\tbare = true\n"
	if len(r.snapshot.Revision) == 64 {
		config = "[core]\n\trepositoryFormatVersion = 1\n\tbare = true\n[extensions]\n\tobjectFormat = sha256\n"
	}
	if err = os.WriteFile(filepath.Join(view.directory, "config"), []byte(config), 0o600); err != nil {
		return view, err
	}
	if err = os.WriteFile(filepath.Join(view.directory, "HEAD"), []byte(r.snapshot.Revision+"\n"), 0o600); err != nil {
		return view, err
	}
	return view, nil
}
