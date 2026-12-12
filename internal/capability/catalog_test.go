package capability

import "testing"

func TestBuiltinCatalogSearchAndDetail(t *testing.T) {
	catalog, err := BuiltinCatalog()
	if err != nil {
		t.Fatal(err)
	}
	matches := catalog.Search("stale knowledge evidence", 2)
	if len(matches) == 0 || matches[0].Name != "maintain-knowledge" {
		t.Fatalf("matches = %+v", matches)
	}
	if matches[0].Triggers == nil {
		t.Fatal("summary collections must not be nil")
	}
	manifest, ok := catalog.Get(matches[0].Name)
	if !ok || len(manifest.Tools) == 0 || manifest.Version != "1" {
		t.Fatalf("manifest = %+v ok=%v", manifest, ok)
	}
	for _, test := range []struct {
		query string
		name  string
	}{
		{"remote repository filtered git", "explore-repository"},
		{"historical search blame provenance", "inspect-git-evidence"},
		{"web search cached page", "research-evidence"},
		{"browser render obscura", "browser-evidence"},
		{"crawl documentation sitemap", "ingest-documentation"},
	} {
		t.Run(test.name, func(t *testing.T) {
			hits := catalog.Search(test.query, 1)
			if len(hits) != 1 || hits[0].Name != test.name {
				t.Fatalf("intent %q routed to %+v, want %q", test.query, hits, test.name)
			}
		})
	}
	all := catalog.Search("", 20)
	for index := 1; index < len(all); index++ {
		if all[index-1].Name > all[index].Name {
			t.Fatalf("empty search is not deterministic: %+v", all)
		}
	}
}
