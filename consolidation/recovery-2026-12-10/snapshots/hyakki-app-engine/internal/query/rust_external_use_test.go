package query

import "testing"

func TestRustExternalUseMatches(t *testing.T) {
	source := "pub mod api { pub use dep::{save as persist, nested::{open, *}}; pub use crate::dep::wrong; }"
	for _, tc := range []struct {
		name, export, imported string
		want                   bool
	}{
		{"grouped alias", "persist", "dep::save", true},
		{"nested group", "open", "dep::nested::open", true},
		{"glob", "*", "dep::nested::*", true},
		{"local path", "wrong", "dep::wrong", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := rustExternalUseMatches(source, []string{"api"}, "dep", tc.export, tc.imported); got != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestExternalWildcardBinding(t *testing.T) {
	bindings, _ := rustReexportBindings("pub use base::*;", nil, nil, true, nil, "2021")
	if bindings["*"] != "base::*" {
		t.Fatalf("got %v", bindings)
	}
	if !rustExternalUseMatches("pub use base::*;", nil, "base", "*", "base::*") {
		t.Fatal("not matched")
	}
}
