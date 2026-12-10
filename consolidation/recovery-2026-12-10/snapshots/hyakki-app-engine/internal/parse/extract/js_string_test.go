package extract

import "testing"

func TestJSStringLiteral(t *testing.T) {
	cases := []struct{ source, want string }{
		{`"not-ready"`, "not-ready"}, {`'it\'s'`, "it's"},
		{`"\x41\u0042\u{43}"`, "ABC"}, {`"\uD83D\uDE00"`, "😀"},
		{`"\n\t\v\0\z"`, "\n\t\v\x00z"}, {"\"ab\\\r\ncd\"", "abcd"},
	}
	for _, tc := range cases {
		got, ok := jsStringLiteral(tc.source)
		if !ok || got != tc.want {
			t.Errorf("%q got %q %v want %q", tc.source, got, ok, tc.want)
		}
	}
	for _, s := range []string{`"\uD800"`, `"\uDC00"`, `"\xXX"`, `"\u{110000}"`, `"\01"`} {
		if _, ok := jsStringLiteral(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}

func TestTypeScriptQuotedEnumMembers(t *testing.T) {
	for _, lang := range []string{"typescript", "tsx"} {
		r := mustExtract(t, lang, `enum Status { "not-ready" = 1, 'smile\uD83D\uDE00' = 2, "hex\x41" = 3 }`)
		for _, name := range []string{"not-ready", "smile😀", "hexA"} {
			found := false
			for _, s := range r.Symbols {
				if s.Name == name && s.Kind == "enum_member" && s.Parent == "Status" {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: missing %q: %+v", lang, name, r.Symbols)
			}
		}
	}
}
