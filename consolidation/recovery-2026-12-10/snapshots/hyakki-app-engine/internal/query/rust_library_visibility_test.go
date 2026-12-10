package query

import "testing"

func TestRustExternalCrateShadowing(t *testing.T) {
	for _, tc := range []struct {
		source string
		want   bool
	}{
		{"use sample::store::save as persist;", false},
		{"use other::sample;", true},
		{"use other::{sample, thing};", true},
		{"use other::thing as sample;", true},
		{"use other::*;", true},
		{"extern crate other as sample;", true},
		{"mod sample {}", true},
	} {
		if got := rustExternalCrateShadowed(tc.source, "sample"); got != tc.want {
			t.Errorf("%q: got %v", tc.source, got)
		}
	}
}
func TestRustExternalCrateRejectsLocalImports(t *testing.T) {
	source := "use crate::store::save as persist; fn f() { persist(); }"
	got := rustImportAliasCallsFromCrate(source, "save", nil, []string{"store"}, nil, true, "sample")
	if len(got) != 0 {
		t.Fatalf("local import treated as external: %v", got)
	}
}
