package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReadOnlyOpenDoesNotCreateOrMigrate(t *testing.T) {
	ctx := context.Background()
	missing := filepath.Join(t.TempDir(), "missing ?#.db")
	if db, err := OpenReadOnly(ctx, missing); err == nil {
		db.Close()
		t.Fatal("created missing index")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing path changed: %v", err)
	}
	path := filepath.Join(t.TempDir(), "old ?#.db")
	writer, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.SetMeta("schema_version", "1"); err != nil {
		t.Fatal(err)
	}
	if db, err := OpenReadOnly(ctx, path); err == nil {
		db.Close()
		t.Fatal("accepted old schema")
	}
	version, err := writer.GetMeta("schema_version")
	if err != nil || version != "1" {
		t.Fatalf("read opening migrated old index: %q %v", version, err)
	}
}

func TestReadOnlyOpenWhileWriterOwnsTransaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "current ?#.db")
	writer, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	generation, err := writer.BeginGeneration(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer generation.Rollback()
	if err := generation.Store.SetMeta("pending", "not published"); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadOnly(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if value, err := reader.GetMeta("pending"); err != nil || value != "" {
		t.Fatalf("observed unpublished value %q: %v", value, err)
	}
	if err := reader.SetMeta("must-not-write", "x"); err == nil {
		t.Fatal("read-only store accepted mutation")
	}
}
