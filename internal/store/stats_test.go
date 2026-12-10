package store

import (
	"fmt"
	"path/filepath"
	"testing"
)

func BenchmarkMeasureAnswerLargeIndex(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "i.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	tx, err := s.db.Begin()
	if err != nil {
		b.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO files(rel_path,lang,size,hash,mtime,indexed_at) VALUES (?, 'go', 1000, 'x', 0, 0)`)
	if err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 10000; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("src/file%05d.go", i)); err != nil {
			b.Fatal(err)
		}
	}
	if err := stmt.Close(); err != nil {
		b.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		b.Fatal(err)
	}
	for _, count := range []int{1, 257} {
		b.Run(fmt.Sprintf("cited-%d", count), func(b *testing.B) {
			answer := make([]SymbolHit, count)
			for i := range answer {
				answer[i].File = fmt.Sprintf("src/file%05d.go", i)
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := s.MeasureAnswer(answer); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestStatsBump(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.BumpStats(1, 100, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.BumpStats(2, 50, 500); err != nil {
		t.Fatal(err)
	}
	st, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Queries != 3 || st.AnswerBytes != 150 || st.BaselineBytes != 1500 {
		t.Fatalf("stats = %+v, want {3 150 1500}", st)
	}
}

func TestFileSizes(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.UpsertFile(File{RelPath: "a.lua", Lang: "lua", Size: 42, Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	m, err := s.FileSizes()
	if err != nil {
		t.Fatal(err)
	}
	if m["a.lua"] != 42 {
		t.Fatalf("FileSizes = %v, want a.lua=42", m)
	}
}

func TestRecordAnswer(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.UpsertFile(File{RelPath: "bar/battery.lua", Lang: "lua", Size: 5000, Hash: "h1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertFile(File{RelPath: "bar/clock.lua", Lang: "lua", Size: 3000, Hash: "h2"}); err != nil {
		t.Fatal(err)
	}
	// An answer that references one indexed file and one unknown string.
	out := []SymbolHit{
		{ID: 1, Name: "battery", Kind: "widget", File: "bar/battery.lua", Line: 12},
		{ID: 2, Name: "elsewhere", Kind: "fn", File: "not/indexed.lua", Line: 1},
	}
	if err := s.RecordAnswer(out); err != nil {
		t.Fatal(err)
	}
	st, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Queries != 1 {
		t.Errorf("Queries = %d, want 1", st.Queries)
	}
	// Baseline counts only the indexed file's size; the unknown path is ignored.
	if st.BaselineBytes != 5000 {
		t.Errorf("BaselineBytes = %d, want 5000 (only the indexed file)", st.BaselineBytes)
	}
	if st.AnswerBytes <= 0 {
		t.Errorf("AnswerBytes = %d, want > 0", st.AnswerBytes)
	}
}

func TestMeasureAnswerDoesNotChangeCounters(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.UpsertFile(File{RelPath: "source.go", Lang: "go", Size: 1000, Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertFile(File{RelPath: "dependent.go", Lang: "go", Size: 500, Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	measurement, err := s.MeasureAnswer([]SymbolHit{{File: "source.go"}, {File: "source.go"}})
	if err != nil || measurement.BaselineBytes != 1000 || measurement.AnswerBytes <= 0 {
		t.Fatalf("measurement = %+v, %v", measurement, err)
	}
	measurement, err = s.MeasureAnswer(map[string]any{"message": "source.go"})
	if err != nil || measurement.BaselineBytes != 0 {
		t.Fatalf("uncited text counted as file: %+v, %v", measurement, err)
	}
	measurement, err = s.MeasureAnswer(map[string]any{"citations": []any{map[string]any{"path": "source.go"}}})
	if err != nil || measurement.BaselineBytes != 1000 {
		t.Fatalf("citation not counted: %+v, %v", measurement, err)
	}
	measurement, err = s.MeasureAnswer(map[string]any{"file": "source.go", "direct_files": []string{"dependent.go", "dependent.go"}, "message": "dependent.go"})
	if err != nil || measurement.BaselineBytes != 1500 {
		t.Fatalf("impact files not counted once: %+v, %v", measurement, err)
	}
	measurement, err = s.MeasureAnswer(map[string]any{"changed_paths": []any{map[string]any{"new_path": "source.go", "old_path": "dependent.go"}, map[string]any{"new_path": "source.go"}}})
	if err != nil || measurement.BaselineBytes != 1000 {
		t.Fatalf("review paths not counted once or unrelated old path counted: %+v, %v", measurement, err)
	}
	large := make([]SymbolHit, 0, 258)
	large = append(large, SymbolHit{File: "source.go"}, SymbolHit{File: "source.go"})
	for i := 0; i < 257; i++ {
		large = append(large, SymbolHit{File: fmt.Sprintf("missing-%d.go", i)})
	}
	measurement, err = s.MeasureAnswer(large)
	if err != nil || measurement.BaselineBytes != 1000 {
		t.Fatalf("large answer counted missing or duplicate files: %+v, %v", measurement, err)
	}
	stats, err := s.Stats()
	if err != nil || stats.Queries != 0 {
		t.Fatalf("stats = %+v, %v", stats, err)
	}
}

func TestMeasureAnswerBatchesLargeCitationSets(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var answer []SymbolHit
	var want int64
	for i := 0; i < 600; i++ {
		name := fmt.Sprintf("src/file%03d.go", i)
		size := int64(i + 1)
		if _, err := s.UpsertFile(File{RelPath: name, Lang: "go", Size: size, Hash: "h"}); err != nil {
			t.Fatal(err)
		}
		answer = append(answer, SymbolHit{File: name}, SymbolHit{File: name})
		want += size
	}
	answer = append(answer, SymbolHit{File: "missing.go"})
	measurement, err := s.MeasureAnswer(answer)
	if err != nil || measurement.BaselineBytes != want {
		t.Fatalf("large citation set: %+v, %v; want baseline %d", measurement, err, want)
	}
}
