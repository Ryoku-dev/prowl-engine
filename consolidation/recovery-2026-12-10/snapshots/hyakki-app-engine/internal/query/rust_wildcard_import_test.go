package query

import "testing"

func TestRustWildcardImportResolution(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		features     []string
		known, want  bool
	}{
		{"enabled", "use crate::store::*; fn run() { save(); }", nil, true, true},
		{"other", "use crate::other::*; fn run() { save(); }", nil, true, false},
		{"ambiguous", "use crate::store::*; use crate::other::*; fn run() { save(); }", nil, true, false},
		{"disabled", "#[cfg(feature=\"x\")] use crate::store::*; fn run() { save(); }", nil, true, false},
		{"unknown", "#[cfg(feature=\"x\")] use crate::store::*; fn run() { save(); }", nil, false, false},
		{"feature", "#[cfg(feature=\"x\")] use crate::store::*; fn run() { save(); }", []string{"x"}, true, true},
		{"unknown competitor", "#[cfg(feature=\"x\")] use crate::other::*; use crate::store::*; fn run() { save(); }", nil, false, false},
		{"shadowed", "use crate::store::*; fn run(save: fn()) { save(); }", nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rustImportAliasCallPositionsForModulesWithFeatures(tc.source, "save", []string{"client"}, []string{"store"}, tc.features, tc.known)
			if (len(got) > 0) != tc.want {
				t.Fatalf("got %v, want resolved %v", got, tc.want)
			}
		})
	}
}
