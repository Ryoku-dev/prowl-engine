package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"regexp"
)

func TestPluginAcceptsReleaseTagVersion(t *testing.T) {
	opts := newUserOpts(t)
	opts.Version = "v9.9.9"
	mustApply(t, opts)
	raw, err := os.ReadFile(filepath.Join(opts.Home, userClientRoot("claude"), ".claude-plugin", "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(manifest.Version) {
		t.Fatalf("client cannot load stamped plugin version %q", manifest.Version)
	}
}
