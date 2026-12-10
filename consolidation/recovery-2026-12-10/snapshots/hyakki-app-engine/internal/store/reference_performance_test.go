package store

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
)

func TestWalkReferenceChunksPreservesOrderAcrossPrefix(t *testing.T) {
	s := openTmp(t)
	for _, file := range []string{"z.ts", "a.ts", "m.ts"} {
		id, err := s.UpsertFile(File{RelPath: file, Lang: "typescript", Hash: file})
		if err != nil {
			t.Fatal(err)
		}
		chunks := make([]Chunk, 1100)
		for i := range chunks {
			text := "target() // λ"
			if i%3 == 0 {
				text = "targetExtra() // λ"
			}
			if i%50 == 0 {
				text += " needle"
			}
			chunks[i] = Chunk{StartLine: i/2 + 1, EndLine: i/2 + 1, Text: text}
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"target", "λ", "needle"} {
		t.Run(name, func(t *testing.T) {
			query := `SELECT f.rel_path,c.start_line,c.text,c.id FROM chunks c JOIN files f ON f.id=c.file_id WHERE instr(c.text,?)>0 ORDER BY f.rel_path,c.start_line,c.id`
			args := []any{name}
			if referenceTermIndexed(name) {
				query = `SELECT f.rel_path,c.start_line,c.text,c.id FROM fts_chunks ft JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id WHERE fts_chunks MATCH ? AND instr(c.text,?)>0 ORDER BY f.rel_path,c.start_line,c.id`
				args = []any{ftsQuote(name), name}
			}
			rows, err := s.sql().Query(query, args...)
			if err != nil {
				t.Fatal(err)
			}
			var want []ChunkBody
			for rows.Next() {
				var chunk ChunkBody
				if err := rows.Scan(&chunk.File, &chunk.StartLine, &chunk.Text, &chunk.ID); err != nil {
					t.Fatal(err)
				}
				want = append(want, chunk)
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			got, err := s.ReferenceChunks(name)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("walk got %d chunks, want %d: %v", len(got), len(want), err)
			}
			var hinted []ChunkBody
			if err := s.WalkReferenceChunksWithOffsetHint(name, 100000, func(chunk ChunkBody) (bool, error) {
				hinted = append(hinted, chunk)
				return true, nil
			}); err != nil || !reflect.DeepEqual(hinted, want) {
				t.Fatalf("hinted walk got %d chunks, want %d: %v", len(hinted), len(want), err)
			}
			var from []ChunkBody
			if err := s.WalkReferenceChunksFrom(name, "m.ts", 200, func(chunk ChunkBody) (bool, error) {
				from = append(from, chunk)
				return true, nil
			}); err != nil {
				t.Fatal(err)
			}
			var suffix []ChunkBody
			for _, chunk := range want {
				if chunk.File > "m.ts" || chunk.File == "m.ts" && chunk.StartLine >= 200 {
					suffix = append(suffix, chunk)
				}
			}
			if !reflect.DeepEqual(from, suffix) {
				t.Fatalf("seek got %d chunks, want %d", len(from), len(suffix))
			}
			for _, limit := range []int{10, 150, 2050} {
				if limit > len(want) {
					continue
				}
				var first []ChunkBody
				if err := s.WalkReferenceChunks(name, func(chunk ChunkBody) (bool, error) {
					first = append(first, chunk)
					return len(first) < limit, nil
				}); err != nil || !reflect.DeepEqual(first, want[:limit]) {
					t.Fatalf("limit %d got %d chunks: %v", limit, len(first), err)
				}
			}
		})
	}
}

func TestReferenceChunkOrderIndexRecreatedForExistingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.sql().Exec(`DROP INDEX idx_chunks_file_line`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenContext(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var count int
	if err := s.sql().QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name='idx_chunks_file_line'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("index count %d, error %v", count, err)
	}
}

func TestMayHaveReferenceBindings(t *testing.T) {
	s := openTmp(t)
	add := func(name string) {
		t.Helper()
		if _, err := s.UpsertFile(File{RelPath: name, Lang: "go", Hash: name}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(python, want bool) {
		t.Helper()
		got, err := s.MayHaveReferenceBindings(python)
		if err != nil || got != want {
			t.Fatalf("includePython=%v: got %v, %v; want %v", python, got, err, want)
		}
	}
	add("main.go")
	check(false, false)
	check(true, false)
	add("client.pyw")
	check(true, true)
	add("client.py")
	check(false, false)
	check(true, true)
	add("client.mts")
	check(false, true)
}

func TestReferenceBindingFilesDeduplicatesAndFindsSplitStatements(t *testing.T) {
	s := openTmp(t)
	for _, fixture := range []struct {
		file   string
		chunks []Chunk
	}{
		{"z.ts", []Chunk{{StartLine: 1, EndLine: 1, Text: "import {"}, {StartLine: 2, EndLine: 2, Text: " target }, target"}}},
		{"a.ts", []Chunk{{StartLine: 1, EndLine: 1, Text: "export target"}, {StartLine: 2, EndLine: 2, Text: "target"}}},
		{"no.ts", []Chunk{{StartLine: 1, EndLine: 1, Text: "target"}}},
	} {
		id, err := s.UpsertFile(File{RelPath: fixture.file, Lang: "typescript", Hash: fixture.file})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, fixture.chunks); err != nil {
			t.Fatal(err)
		}
	}
	files, err := s.ReferenceBindingFiles("target")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files, []string{"a.ts", "z.ts"}) {
		t.Fatalf("files = %v", files)
	}
}

func TestReferenceWildcardExportFilesDeduplicatesAndFindsSplitStatements(t *testing.T) {
	s := openTmp(t)
	for _, fixture := range []struct {
		file   string
		chunks []Chunk
	}{
		{"z.ts", []Chunk{{StartLine: 1, EndLine: 1, Text: "export"}, {StartLine: 2, EndLine: 2, Text: "* from './mod'"}}},
		{"a.ts", []Chunk{{StartLine: 1, EndLine: 1, Text: "export * from './mod'"}, {StartLine: 2, EndLine: 2, Text: "export * from './other'"}}},
		{"no.ts", []Chunk{{StartLine: 1, EndLine: 1, Text: "export const x = 1"}}},
	} {
		id, err := s.UpsertFile(File{RelPath: fixture.file, Lang: "typescript", Hash: fixture.file})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, fixture.chunks); err != nil {
			t.Fatal(err)
		}
	}
	files, err := s.ReferenceWildcardExportFiles()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(files, []string{"a.ts", "z.ts"}) {
		t.Fatalf("files = %v", files)
	}
}

func BenchmarkReferenceBindingFilesManyMatchesPerFile(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 10; i++ {
		id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%02d.ts", i), Lang: "typescript", Hash: "x"})
		if err != nil {
			b.Fatal(err)
		}
		chunks := make([]Chunk, 1000)
		for j := range chunks {
			chunks[j] = Chunk{StartLine: j + 1, EndLine: j + 1, Text: "target()"}
		}
		if i == 0 {
			chunks[len(chunks)-1].Text = "import target"
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.ReferenceBindingFiles("target"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWalkReferenceChunksFirstPage(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 100; i++ {
		id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%03d.ts", i), Lang: "typescript", Hash: "x"})
		if err != nil {
			b.Fatal(err)
		}
		chunks := make([]Chunk, 1000)
		for j := range chunks {
			chunks[j] = Chunk{StartLine: j + 1, EndLine: j + 1, Text: "target()"}
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seen := 0
		if err := s.WalkReferenceChunks("target", func(ChunkBody) (bool, error) {
			seen++
			return seen < 41, nil
		}); err != nil {
			b.Fatal(err)
		}
		if seen != 41 {
			b.Fatalf("got %d chunks", seen)
		}
	}
}

func BenchmarkMayHaveReferenceBindings(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 10; i++ {
		if _, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%02d.go", i), Lang: "go", Hash: "x"}); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if got, err := s.MayHaveReferenceBindings(false); err != nil || got {
			b.Fatalf("got %v, %v", got, err)
		}
	}
}

func BenchmarkWalkReferenceChunksSparseFirstPage(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 100; i++ {
		id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%03d.ts", i), Lang: "typescript", Hash: "x"})
		if err != nil {
			b.Fatal(err)
		}
		chunks := make([]Chunk, 1000)
		for j := range chunks {
			text := "unrelated()"
			if i == 99 {
				text = "target()"
			}
			chunks[j] = Chunk{StartLine: j + 1, EndLine: j + 1, Text: text}
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		seen := 0
		if err := s.WalkReferenceChunks("target", func(ChunkBody) (bool, error) {
			seen++
			return seen < 41, nil
		}); err != nil {
			b.Fatal(err)
		}
		if seen != 41 {
			b.Fatalf("got %d chunks", seen)
		}
	}
}

func BenchmarkWalkReferenceChunksLaterPage(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < 100; i++ {
		id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%03d.ts", i), Lang: "typescript", Hash: "x"})
		if err != nil {
			b.Fatal(err)
		}
		chunks := make([]Chunk, 1000)
		for j := range chunks {
			chunks[j] = Chunk{StartLine: j + 1, EndLine: j + 1, Text: "target()"}
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("adaptive", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			seen := 0
			if err := s.WalkReferenceChunks("target", func(ChunkBody) (bool, error) {
				seen++
				return seen < 1041, nil
			}); err != nil {
				b.Fatal(err)
			}
			if seen != 1041 {
				b.Fatalf("got %d chunks", seen)
			}
		}
	})
	b.Run("fts-sort", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			rows, err := s.sql().Query(`SELECT f.rel_path,c.start_line,c.text FROM fts_chunks ft
				JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id
				WHERE fts_chunks MATCH ? AND instr(c.text,?)>0
				ORDER BY f.rel_path,c.start_line,c.id`, ftsQuote("target"), "target")
			if err != nil {
				b.Fatal(err)
			}
			seen := 0
			for rows.Next() {
				var chunk ChunkBody
				if err := rows.Scan(&chunk.File, &chunk.StartLine, &chunk.Text); err != nil {
					b.Fatal(err)
				}
				seen++
				if seen == 1041 {
					break
				}
			}
			if err := rows.Close(); err != nil || seen != 1041 {
				b.Fatalf("got %d chunks, error %v", seen, err)
			}
		}
	})
}

func BenchmarkWalkReferenceChunksDeepPage(b *testing.B) {
	for _, density := range []struct {
		name string
		step int
	}{{"dense", 1}, {"sparse", 5}} {
		b.Run(density.name, func(b *testing.B) {
			s, err := Open(filepath.Join(b.TempDir(), "index.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer s.Close()
			for i := 0; i < 100; i++ {
				id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%03d.ts", i), Lang: "typescript", Hash: "x"})
				if err != nil {
					b.Fatal(err)
				}
				chunks := make([]Chunk, 1000)
				for j := range chunks {
					text := "unrelated()"
					if j%density.step == 0 {
						text = "target()"
					}
					chunks[j] = Chunk{StartLine: j + 1, EndLine: j + 1, Text: text}
				}
				if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
					b.Fatal(err)
				}
			}
			b.Run("adaptive", func(b *testing.B) {
				for i := 0; i < b.N; i++ {
					seen := 0
					if err := s.WalkReferenceChunksWithOffsetHint("target", 3000, func(ChunkBody) (bool, error) {
						seen++
						return seen < 3041, nil
					}); err != nil || seen != 3041 {
						b.Fatalf("got %d chunks, error %v", seen, err)
					}
				}
			})
			b.Run("unhinted", func(b *testing.B) {
				for i := 0; i < b.N; i++ {
					seen := 0
					if err := s.WalkReferenceChunks("target", func(ChunkBody) (bool, error) {
						seen++
						return seen < 3041, nil
					}); err != nil || seen != 3041 {
						b.Fatalf("got %d chunks, error %v", seen, err)
					}
				}
			})
			b.Run("seek", func(b *testing.B) {
				file := fmt.Sprintf("file%03d.ts", 3000/(1000/density.step))
				for i := 0; i < b.N; i++ {
					seen := 0
					if err := s.WalkReferenceChunksFrom("target", file, 1, func(ChunkBody) (bool, error) {
						seen++
						return seen < 41, nil
					}); err != nil || seen != 41 {
						b.Fatalf("got %d chunks, error %v", seen, err)
					}
				}
			})
			b.Run("fts-sort", func(b *testing.B) {
				for i := 0; i < b.N; i++ {
					rows, err := s.sql().Query(`SELECT f.rel_path,c.start_line,c.text FROM fts_chunks ft
						JOIN chunks c ON c.id=ft.rowid JOIN files f ON f.id=c.file_id
						WHERE fts_chunks MATCH ? AND instr(c.text,?)>0
						ORDER BY f.rel_path,c.start_line,c.id`, ftsQuote("target"), "target")
					if err != nil {
						b.Fatal(err)
					}
					seen := 0
					for rows.Next() {
						var chunk ChunkBody
						if err := rows.Scan(&chunk.File, &chunk.StartLine, &chunk.Text); err != nil {
							b.Fatal(err)
						}
						seen++
						if seen == 3041 {
							break
						}
					}
					if err := rows.Close(); err != nil || seen != 3041 {
						b.Fatalf("got %d chunks, error %v", seen, err)
					}
				}
			})
		})
	}
}

func BenchmarkReferenceCursorGenerationCommit(b *testing.B) {
	benchmarkReferenceCursorGenerationCommit(b, 100, false)
}

func BenchmarkReferenceCursorGenerationCommitMillion(b *testing.B) {
	benchmarkReferenceCursorGenerationCommit(b, 1000, false)
}

func BenchmarkReferenceCursorColdMillion(b *testing.B) {
	benchmarkReferenceCursorGenerationCommit(b, 1000, true)
}

func benchmarkReferenceCursorGenerationCommit(b *testing.B, files int, cold bool) {
	s, err := Open(filepath.Join(b.TempDir(), "index.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	for i := 0; i < files; i++ {
		id, err := s.UpsertFile(File{RelPath: fmt.Sprintf("file%03d.ts", i), Lang: "typescript", Hash: "x"})
		if err != nil {
			b.Fatal(err)
		}
		chunks := make([]Chunk, 1000)
		for j := range chunks {
			chunks[j] = Chunk{StartLine: j + 1, EndLine: j + 1, Text: "target()"}
		}
		if err := s.ReplaceFileGraph(id, nil, nil, nil, chunks); err != nil {
			b.Fatal(err)
		}
	}
	initial, err := s.BeginGeneration(context.Background())
	if err != nil {
		b.Fatal(err)
	}
	if err := initial.Commit(); err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if cold {
			b.StopTimer()
			if _, err := s.sql().Exec(`DELETE FROM meta WHERE key='reference_cursor_disjoint'`); err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
		}
		g, err := s.BeginGeneration(context.Background())
		if err != nil {
			b.Fatal(err)
		}
		if err := g.Commit(); err != nil {
			b.Fatal(err)
		}
	}
}
