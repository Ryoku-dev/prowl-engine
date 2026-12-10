package store

import (
	"context"
	"testing"
)

func TestOpenMemoryUsesIsolatedFilelessStorage(t *testing.T) {
	first, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	var sequence int
	var name, file string
	if err := first.db.QueryRow(`PRAGMA database_list`).Scan(&sequence, &name, &file); err != nil {
		t.Fatal(err)
	}
	if name != "main" || file != "" {
		t.Fatalf("expected a fileless database, got name=%q file=%q", name, file)
	}
	var tempStore int
	if err := first.db.QueryRow(`PRAGMA temp_store`).Scan(&tempStore); err != nil || tempStore != 2 {
		t.Fatalf("expected in-memory temporary storage, got %d, %v", tempStore, err)
	}
	var journal string
	if err := first.db.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil || journal != "memory" {
		t.Fatalf("expected in-memory journal, got %q, %v", journal, err)
	}
	generation, err := first.BeginGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := generation.Store.SetMeta("private_value", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := generation.Commit(); err != nil {
		t.Fatal(err)
	}
	if got, err := first.GetMeta("private_value"); err != nil || got != "secret" {
		t.Fatalf("first store lost data: %q, %v", got, err)
	}
	if got, err := second.GetMeta("private_value"); err != nil || got != "" {
		t.Fatalf("second store saw data from first: %q, %v", got, err)
	}
	connection, err := first.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	other, err := first.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.QueryRowContext(context.Background(), `PRAGMA temp_store`).Scan(&tempStore); err != nil || tempStore != 2 {
		t.Fatalf("second connection temp store = %d, %v", tempStore, err)
	}
	var shared string
	if err := other.QueryRowContext(context.Background(), `SELECT value FROM meta WHERE key='private_value'`).Scan(&shared); err != nil || shared != "secret" {
		t.Fatalf("second connection did not share the index: %q, %v", shared, err)
	}
}
