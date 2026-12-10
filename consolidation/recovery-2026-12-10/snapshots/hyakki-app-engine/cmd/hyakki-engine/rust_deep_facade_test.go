package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWorkerRustDeepFacade(t *testing.T) {
	for _, tc := range []struct {
		name, middle, dep string
		features          []string
		want              bool
	}{
		{"renamed", "pub use renamed::persist as perform;", `renamed={package="facade",path="../facade"}`, nil, true},
		{"private", "use facade::persist as perform;", `facade={path="../facade"}`, nil, false},
		{"disabled", "#[cfg(feature=\"extra\")] pub use facade::persist as perform;", `facade={path="../facade"}`, nil, false},
		{"enabled", "#[cfg(feature=\"extra\")] pub use facade::persist as perform;", `facade={path="../facade"}`, []string{"extra"}, true},
		{"wrong dependency", "pub use wrong::persist as perform;", `facade={path="../facade"}`, nil, false},
		{"shadowed", "mod facade {} pub use facade::persist as perform;", `facade={path="../facade"}`, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			files := map[string]string{
				"Cargo.toml":        "[workspace]\nmembers=[\"base\",\"facade\",\"middle\",\"app\"]\n",
				"base/Cargo.toml":   "[package]\nname=\"base\"\nversion=\"0.1.0\"\nedition=\"2021\"\n",
				"base/src/lib.rs":   "pub fn save() {}\n",
				"facade/Cargo.toml": "[package]\nname=\"facade\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\nbase={path=\"../base\"}\n",
				"facade/src/lib.rs": "pub use base::save as persist;\n",
				"middle/Cargo.toml": "[package]\nname=\"middle\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[features]\nextra=[]\n[dependencies]\n" + tc.dep + "\n",
				"middle/src/lib.rs": tc.middle,
				"app/Cargo.toml":    "[package]\nname=\"app\"\nversion=\"0.1.0\"\nedition=\"2021\"\n[dependencies]\nmiddle={path=\"../middle\"}\n",
				"app/src/main.rs":   "use middle::perform as invoke; fn main() { invoke(); invoke(); }\n",
			}
			for name, body := range files {
				p := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", CargoPackageFeatures: map[string][]string{"base/Cargo.toml": {}, "facade/Cargo.toml": {}, "middle/Cargo.toml": tc.features, "app/Cargo.toml": {}}})
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				CallSites []struct {
					File string `json:"file"`
				} `json:"call_sites"`
			}
			if err := json.Unmarshal(result.Result, &got); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, call := range got.CallSites {
				if call.File == "app/src/main.rs" {
					found = true
				}
			}
			if found != tc.want {
				t.Fatalf("found %v want %v: %s", found, tc.want, result.Result)
			}
			if tc.want {
				type page struct {
					Generation string            `json:"generation"`
					NextCursor string            `json:"next_cursor"`
					NextOffset *int              `json:"next_offset"`
					CallSites  []json.RawMessage `json:"call_sites"`
				}
				base := request{Root: root, State: state, Operation: "references", Query: "save", ReferenceLimit: 1, CargoPackageFeatures: map[string][]string{"base/Cargo.toml": {}, "facade/Cargo.toml": {}, "middle/Cargo.toml": tc.features, "app/Cargo.toml": {}}}
				read := func(req request) page {
					t.Helper()
					result, err := w.query(context.Background(), req)
					if err != nil {
						t.Fatal(err)
					}
					var p page
					if err := json.Unmarshal(result.Result, &p); err != nil {
						t.Fatal(err)
					}
					return p
				}
				first := read(base)
				if first.NextCursor == "" || first.NextOffset == nil {
					t.Fatalf("missing continuation: %+v", first)
				}
				cursor, offset := first.NextCursor, first.NextOffset
				for i := 0; offset != nil; i++ {
					if i > 100 || cursor == "" {
						t.Fatal("pagination did not terminate")
					}
					c, o := base, base
					c.ReferenceCursor = cursor
					o.ReferenceOffset = *offset
					o.ReferenceGeneration = first.Generation
					a, b := read(c), read(o)
					if !reflect.DeepEqual(a.CallSites, b.CallSites) || (a.NextOffset == nil) != (b.NextOffset == nil) {
						t.Fatalf("cursor %+v != offset %+v", a, b)
					}
					cursor, offset = a.NextCursor, a.NextOffset
				}
			}
		})
	}
}
