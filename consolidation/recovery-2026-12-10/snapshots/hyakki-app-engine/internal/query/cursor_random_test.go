package query

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestCursorMatchesOffsetWithRandomOverlaps(t *testing.T) {
	for seed := int64(0); seed < 30; seed++ {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			def, err := s.UpsertFile(store.File{RelPath: "def.ts", Lang: "typescript", Hash: "d"})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.ReplaceFileGraph(def, []store.Symbol{{Name: "Save", Kind: "function", StartLine: 1, EndLine: 1}}, nil, nil, []store.Chunk{{StartLine: 1, EndLine: 1, Text: "export function Save() {}"}}); err != nil {
				t.Fatal(err)
			}
			for f := 0; f < 3; f++ {
				file, err := s.UpsertFile(store.File{RelPath: fmt.Sprintf("caller%d.ts", f), Lang: "typescript", Hash: "c"})
				if err != nil {
					t.Fatal(err)
				}
				var chunks []store.Chunk
				for i := 0; i < 12; i++ {
					start, length := 1+rng.Intn(12), 1+rng.Intn(4)
					lines := make([]string, length)
					for j := range lines {
						switch rng.Intn(3) {
						case 0:
							lines[j] = "Skip();"
						case 1:
							lines[j] = "Save();"
						default:
							lines[j] = "Save(); Save();"
						}
					}
					chunks = append(chunks, store.Chunk{StartLine: start, EndLine: start + length - 1, Text: strings.Join(lines, "\n")})
				}
				if err := s.ReplaceFileGraph(file, nil, nil, nil, chunks); err != nil {
					t.Fatal(err)
				}
			}
			g, err := s.BeginGeneration(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if err := g.Commit(); err != nil {
				t.Fatal(err)
			}
			q := New(s)
			for limit := 1; limit <= 5; limit++ {
				first, err := q.ReferencesPage("Save", 0, limit)
				if err != nil {
					t.Fatal(err)
				}
				cursor, offset := first.NextCursor, first.NextOffset
				for pages := 0; offset != nil; pages++ {
					if pages > 200 || cursor == "" {
						t.Fatalf("seed %d limit %d missing cursor at page %d", seed, limit, pages)
					}
					got, err := q.ReferencesPageCursor("Save", cursor, limit)
					if err != nil {
						t.Fatal(err)
					}
					want, err := q.ReferencesPageGeneration("Save", *offset, limit, first.Generation)
					if err != nil || !reflect.DeepEqual(got.CallSites, want.CallSites) || (got.NextOffset == nil) != (want.NextOffset == nil) {
						t.Fatalf("seed %d limit %d offset %d: got %+v, want %+v, err %v", seed, limit, *offset, got, want, err)
					}
					cursor, offset = got.NextCursor, got.NextOffset
				}
			}
		})
	}
}
