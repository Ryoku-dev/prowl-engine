package extract

import (
	"strings"
	"testing"
)

func TestGoEmbeddedFields(t *testing.T) {
	src := "package x\ntype C struct { Base; *Other; io.Reader; *pkg.Box[int]; Named string }\n"
	result := mustExtract(t, "go", src)
	counts := map[string]int{}
	for _, symbol := range result.Symbols {
		if symbol.Kind != "field" {
			continue
		}
		counts[symbol.Name]++
		if symbol.Parent != "C" || symbol.ParentOffset == 0 || symbol.NameOffset == 0 || !strings.HasPrefix(src[symbol.NameOffset-1:], symbol.Name) {
			t.Errorf("invalid field ownership or position: %+v", symbol)
		}
	}
	for _, name := range []string{"Base", "Other", "Reader", "Box", "Named"} {
		if counts[name] != 1 {
			t.Errorf("field %s count = %d, want 1: %v", name, counts[name], counts)
		}
	}
}

func TestGoEmbeddedFieldOwnersAndIncompleteCode(t *testing.T) {
	src := "package x\ntype Alias = struct { *pkg.Box[int] }\ntype Outer struct { Inner struct { io.Reader }; *Base }\ntype Broken struct { pkg. }\n"
	result := mustExtract(t, "go", src)
	owners := map[string]string{}
	for _, symbol := range result.Symbols {
		if symbol.Kind == "field" {
			owners[symbol.Name] = symbol.Parent
		}
	}
	for name, want := range map[string]string{"Box": "Alias", "Inner": "Outer", "Reader": "", "Base": "Outer"} {
		got, ok := owners[name]
		if !ok || got != want {
			t.Errorf("field %s owner = %q (present %v), want %q; got %v", name, got, ok, want, owners)
		}
	}
}
