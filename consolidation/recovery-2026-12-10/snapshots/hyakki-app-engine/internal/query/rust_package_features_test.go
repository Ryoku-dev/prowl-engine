package query

import (
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestCargoPackageFeaturesCanonicalGeneration(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	supplied := map[string][]string{"one/Cargo.toml": {"b", "a", "a"}, "two/Cargo.toml": {}}
	a, err := New(s).WithCargoPackageFeatures(supplied)
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(s).WithCargoPackageFeatures(map[string][]string{"two/Cargo.toml": {}, "one/Cargo.toml": {"a", "b"}})
	if err != nil {
		t.Fatal(err)
	}
	first, err := a.referenceGeneration()
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.referenceGeneration()
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("equivalent features differ: %s %s", first, second)
	}
	supplied["one/Cargo.toml"][0] = "changed"
	after, err := a.referenceGeneration()
	if err != nil || first != after {
		t.Fatalf("feature input mutation changed generation: %s %v", after, err)
	}
	c, err := New(s).WithCargoPackageFeatures(map[string][]string{"one/Cargo.toml": {"b"}})
	if err != nil {
		t.Fatal(err)
	}
	different, err := c.referenceGeneration()
	if err != nil || different == first {
		t.Fatalf("different context shared generation: %s %v", different, err)
	}
	for _, bad := range []string{"../Cargo.toml", "x/../Cargo.toml", "/Cargo.toml", "x\\Cargo.toml", "x/mod.toml"} {
		if _, err := New(s).WithCargoPackageFeatures(map[string][]string{bad: {}}); err == nil {
			t.Errorf("accepted path %q", bad)
		}
	}
}
