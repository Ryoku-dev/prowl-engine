package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWorkerAliasCursorMatchesOffsetPages(t *testing.T) {
	for _, tc := range []struct {
		name, symbol string
		want         int
		files        map[string]string
	}{
		{"typescript", "save", 4, map[string]string{
			"store.ts":  "export function save() {}\nsave();\n",
			"caller.ts": "import { save, save as persist } from './store';\nsave(); persist(); persist();\n",
		}},
		{"typescript_incomplete", "save", 3, map[string]string{
			"store.ts":  "export function save() {}\n",
			"caller.ts": "import { save, save as persist, save as second } from './store';\nsave(); persist(); second(); (\npersist(); second();\nsecond();\n",
		}},
		{"python", "save", 3, map[string]string{
			"store.py":  "def save():\n    pass\nsave()\n",
			"caller.py": "from store import save as persist\npersist(); persist()\n",
		}},
		{"python_windows_script", "save", 3, map[string]string{
			"store.py":   "def save():\n    pass\nsave()\n",
			"caller.pyw": "from store import save as persist\npersist(); persist()\n",
		}},
		{"rust", "save", 3, map[string]string{
			"Cargo.toml":    "[package]\nname = \"sample\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
			"src/lib.rs":    "mod store;\nmod client;\n",
			"src/store.rs":  "pub fn save() {}\nfn direct() { save(); }\n",
			"src/client.rs": "use crate::store::save as persist;\nfn run() { persist(); persist(); }\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			for name, source := range tc.files {
				file := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			type page struct {
				Generation string            `json:"generation"`
				NextCursor string            `json:"next_cursor"`
				NextOffset *int              `json:"next_offset"`
				CallSites  []json.RawMessage `json:"call_sites"`
			}
			read := func(req request) page {
				t.Helper()
				result, err := w.query(context.Background(), req)
				if err != nil {
					t.Fatal(err)
				}
				var got page
				if err := json.Unmarshal(result.Result, &got); err != nil {
					t.Fatal(err)
				}
				return got
			}
			first := read(request{Root: root, State: state, Operation: "references", Query: tc.symbol, ReferenceLimit: 1})
			if first.NextCursor == "" || first.NextOffset == nil || len(first.CallSites) != 1 {
				t.Fatalf("first page: %+v", first)
			}
			cursor, offset := first.NextCursor, *first.NextOffset
			seen := append([]json.RawMessage(nil), first.CallSites...)
			for cursor != "" {
				viaCursor := read(request{Root: root, State: state, Operation: "references", Query: tc.symbol, ReferenceLimit: 1, ReferenceCursor: cursor})
				viaOffset := read(request{Root: root, State: state, Operation: "references", Query: tc.symbol, ReferenceLimit: 1, ReferenceOffset: offset, ReferenceGeneration: first.Generation})
				if !reflect.DeepEqual(viaCursor.CallSites, viaOffset.CallSites) || (viaCursor.NextOffset == nil) != (viaOffset.NextOffset == nil) {
					t.Fatalf("cursor %+v differs from offset %+v", viaCursor, viaOffset)
				}
				seen = append(seen, viaCursor.CallSites...)
				cursor = viaCursor.NextCursor
				if viaCursor.NextOffset != nil {
					offset = *viaCursor.NextOffset
				}
			}
			if len(seen) != tc.want {
				t.Fatalf("expected %d base and alias calls, got %s", tc.want, seen)
			}
		})
	}
}

func TestWorkerCursorMatchesOffsetsRandomAliases(t *testing.T) {
	for seed := int64(0); seed < 8; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			root, state := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "store.ts"), []byte("export function save() {}\nsave();\n"), 0600); err != nil {
				t.Fatal(err)
			}
			for f := 0; f < 3; f++ {
				source := "import { save, save as a, save as b } from './store';\n"
				for line := 0; line < 4; line++ {
					for j := 0; j < 1+rng.Intn(3); j++ {
						source += []string{"save(); ", "a(); ", "b(); "}[rng.Intn(3)]
					}
					if line == 1 && seed%2 == 0 {
						source += "("
					}
					source += "\n"
				}
				if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("caller%d.ts", f)), []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}
			w := newWorker()
			defer w.close()
			type page struct {
				Generation string            `json:"generation"`
				NextCursor string            `json:"next_cursor"`
				NextOffset *int              `json:"next_offset"`
				CallSites  []json.RawMessage `json:"call_sites"`
			}
			read := func(req request) page {
				t.Helper()
				res, err := w.query(context.Background(), req)
				if err != nil {
					t.Fatal(err)
				}
				var p page
				if err := json.Unmarshal(res.Result, &p); err != nil {
					t.Fatal(err)
				}
				return p
			}
			for limit := 1; limit <= 3; limit++ {
				first := read(request{Root: root, State: state, Operation: "references", Query: "save", ReferenceLimit: limit})
				cursor, offset := first.NextCursor, first.NextOffset
				for count := 0; offset != nil; count++ {
					if count > 100 || cursor == "" {
						t.Fatalf("seed %d limit %d missing cursor", seed, limit)
					}
					got := read(request{Root: root, State: state, Operation: "references", Query: "save", ReferenceLimit: limit, ReferenceCursor: cursor})
					want := read(request{Root: root, State: state, Operation: "references", Query: "save", ReferenceLimit: limit, ReferenceOffset: *offset, ReferenceGeneration: first.Generation})
					if !reflect.DeepEqual(got.CallSites, want.CallSites) || (got.NextOffset == nil) != (want.NextOffset == nil) {
						t.Fatalf("seed %d limit %d offset %d cursor %+v offset %+v", seed, limit, *offset, got, want)
					}
					cursor, offset = got.NextCursor, got.NextOffset
				}
			}
		})
	}
}

func BenchmarkWorkerAliasCursor(b *testing.B) {
	root, state := b.TempDir(), b.TempDir()
	if err := os.WriteFile(filepath.Join(root, "store.ts"), []byte("export function save() {}\nsave();\n"), 0600); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("client%03d.ts", i)), []byte("import { save as persist } from './store';\npersist();\n"), 0600); err != nil {
			b.Fatal(err)
		}
	}
	w := newWorker()
	defer w.close()
	first, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", ReferenceLimit: 1})
	if err != nil {
		b.Fatal(err)
	}
	var initial struct {
		Generation string `json:"generation"`
	}
	if err := json.Unmarshal(first.Result, &initial); err != nil {
		b.Fatal(err)
	}
	deep, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", ReferenceOffset: 150, ReferenceGeneration: initial.Generation, ReferenceLimit: 1})
	if err != nil {
		b.Fatal(err)
	}
	var p struct {
		NextCursor string `json:"next_cursor"`
		NextOffset *int   `json:"next_offset"`
	}
	if err := json.Unmarshal(deep.Result, &p); err != nil || p.NextCursor == "" || p.NextOffset == nil {
		b.Fatalf("deep page %s %v", deep.Result, err)
	}
	b.Run("cursor", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", ReferenceCursor: p.NextCursor, ReferenceLimit: 1}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("offset", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if _, err := w.query(context.Background(), request{Root: root, State: state, Operation: "references", Query: "save", ReferenceOffset: *p.NextOffset, ReferenceGeneration: initial.Generation, ReferenceLimit: 1}); err != nil {
				b.Fatal(err)
			}
		}
	})
}
