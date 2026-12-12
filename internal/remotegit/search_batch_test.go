package remotegit

import (
	"context"
	"fmt"
	"testing"

	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
)

func TestAdaptiveSearchRetainsUnprocessedBatchMembersAcrossPages(t *testing.T) {
	testEnvironment(t)
	fixture := newFixture(t)
	var entries []object.Entry
	for i := range 20 {
		name := fmt.Sprintf("f%02d.txt", i)
		body := fmt.Sprintf("needle %d\n", i)
		if i == 0 {
			body = "no match here\n"
		}
		data := []byte(body)
		oid := object.Hash(object.Blob, data)
		fixture.objects[oid] = pack.Raw{OID: oid, Type: object.Blob, Data: data}
		entries = append(entries, object.Entry{Name: name, Mode: object.ModeFile, OID: oid})
	}
	pinFixtureTree(fixture, entries)
	server := serveFixture(t, fixture)
	client := server.client(t, "paged-search", Limits{})
	repo, _, err := client.Open(context.Background(), OpenRequest{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	next := ""
	complete := false
	for range 25 {
		page, err := repo.Search(context.Background(), SearchRequest{Query: "needle", Limit: 1, Next: next})
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range page.Matches {
			if seen[match.Path] {
				t.Fatalf("repeated prefetched member: %s", match.Path)
			}
			seen[match.Path] = true
			if match.Line != 1 {
				t.Fatalf("wrong line: %#v", match)
			}
		}
		if page.Coverage.Complete {
			complete = true
			break
		}
		if page.Coverage.Next == "" {
			t.Fatalf("lost buffered candidates: %#v", page.Coverage)
		}
		next = page.Coverage.Next
	}
	if !complete || len(seen) != 19 {
		t.Fatalf("lost batch members: complete=%v matches=%v", complete, seen)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	adapted := false
	for _, size := range server.batches {
		if size > 8 {
			t.Fatalf("oversize blob batch %d", size)
		}
		if size == 8 {
			adapted = true
		}
	}
	if !adapted || server.blobWants != 20 {
		t.Fatalf("bad adaptive coverage: requests=%v blobs=%d", server.batches, server.blobWants)
	}
}
