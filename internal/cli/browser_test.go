package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/application"
)

func TestBrowserActionsRejectUnknownFieldsAndTrailingCommands(t *testing.T) {
	for _, raw := range []string{
		`[{"kind":"fill","selector":"#field","javascript":"secret"}]`,
		`[{"kind":"wait_ready","selector":"#field"}] {"kind":"click"}`,
		`{"kind":"click","selector":"#submit"}`,
		`[` + strings.Repeat(`{"kind":"wait_ready","selector":"#field"},`, 32) + `{"kind":"wait_ready","selector":"#field"}]`,
	} {
		if _, err := browserActions(raw); err == nil {
			t.Fatalf("accepted invalid actions: %s", raw)
		}
	}
	// Value content is data, not a generated script or a shell command.
	raw, _ := json.Marshal([]map[string]string{{"kind": "fill", "selector": "#field", "value": "'\\\"; document.cookie"}})
	actions, err := browserActions(string(raw))
	if err != nil || len(actions) != 1 || actions[0].Value != "'\\\"; document.cookie" {
		t.Fatalf("encoded action value lost: %+v %v", actions, err)
	}
}

func TestBrowserScreenshotExportIsPrivateAndNeverOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "page.png")
	png := []byte("\x89PNG\r\n\x1a\nfixture")
	artifact, err := exportBrowserPNG(path, png)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.Bytes != len(png) || !artifact.Exported || artifact.SHA256 == "" {
		t.Fatalf("incomplete export identity: %+v", artifact)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("private PNG mode: %o", info.Mode().Perm())
	}
	if _, err := exportBrowserPNG(path, []byte("\x89PNG\r\n\x1a\nreplacement")); err == nil {
		t.Fatal("screenshot export overwrote existing artifact")
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, png) {
		t.Fatalf("existing export changed: %v", err)
	}
}

func TestBrowserResultNeverSerializesScreenshotBytes(t *testing.T) {
	encoded, err := json.Marshal(application.BrowserResult{PNG: []byte("private screenshot bytes"), Screenshot: &application.BrowserArtifact{Path: "page.png", Exported: true}})
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	if _, ok := value["png"]; ok {
		t.Fatal("PNG leaked into ordinary structured context")
	}
	if _, ok := value["PNG"]; ok {
		t.Fatal("PNG leaked into ordinary structured context")
	}
	if _, ok := value["screenshot"]; !ok {
		t.Fatal("explicit export metadata missing")
	}
}
