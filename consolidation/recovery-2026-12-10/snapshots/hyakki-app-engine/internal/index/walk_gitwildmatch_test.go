package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestWalkGitignoreRecursiveAndRootAnchoredPatterns(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		".gitignore":               "**/generated/*.ts\n/root.ts\nassets/**/bundle.js\n",
		"root.ts":                  "export const root = 1\n",
		"deep/root.ts":             "export const nested = 1\n",
		"generated/a.ts":           "export const a = 1\n",
		"deep/more/generated/b.ts": "export const b = 1\n",
		"assets/bundle.js":         "export const a = 1\n",
		"assets/nested/bundle.js":  "export const b = 1\n",
	}
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	got, err := Walk(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name := range files {
		if name == ".gitignore" {
			continue
		}
		gitIgnored := exec.Command("git", "-C", root, "check-ignore", "-q", "--", name).Run() == nil
		if slices.Contains(got, name) == gitIgnored {
			t.Errorf("%s: indexed=%v git ignored=%v", name, slices.Contains(got, name), gitIgnored)
		}
	}
}
