package query

import (
	"reflect"
	"testing"
)

func TestRustReexportBindings(t *testing.T) {
	cases := []struct {
		name, source string
		module       []string
		features     []string
		known        bool
		want         map[string]string
		limited      bool
	}{
		{name: "alias", source: "pub use crate::store::save as persist;", want: map[string]string{"persist": "store::save"}},
		{name: "root unqualified", source: "pub use store::save as persist;", want: map[string]string{"persist": "store::save"}, limited: true},
		{name: "nested unqualified uncertain", source: "pub use store::save as persist;", module: []string{"api"}, want: map[string]string{}, limited: true},
		{name: "grouped", source: "pub use super::store::{save as persist, open};", module: []string{"api"}, want: map[string]string{"api::persist": "store::save", "api::open": "store::open"}},
		{name: "glob", source: "pub use crate::store::*;", want: map[string]string{"*": "store::*"}},
		{name: "unknown feature", source: "#[cfg(feature = \"x\")] pub use crate::store::save as persist;", want: map[string]string{}, limited: true},
		{name: "enabled feature", source: "#[cfg(feature = \"x\")] pub use crate::store::save as persist;", features: []string{"x"}, known: true, want: map[string]string{"persist": "store::save"}},
		{name: "conflict", source: "pub use crate::store::save as persist; pub use crate::other::save as persist;", want: map[string]string{}, limited: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, limited := rustReexportBindings(tc.source, tc.module, tc.features, tc.known, nil)
			if !reflect.DeepEqual(got, tc.want) || limited != tc.limited {
				t.Fatalf("got %v limited %v", got, limited)
			}
		})
	}
}
