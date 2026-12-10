package extract

import "testing"

func TestJavaCSharpEnumMembers(t *testing.T) {
	for _, tc := range []struct{ lang, source string }{
		{"java", `enum State { IDLE, ACTIVE(1); State() {} State(int n) {} }`},
		{"csharp", `enum State { IDLE, ACTIVE = 1 }`},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			r := mustExtract(t, tc.lang, tc.source)
			for _, name := range []string{"IDLE", "ACTIVE"} {
				found := false
				for _, s := range r.Symbols {
					if s.Name == name && s.Kind == "enum_member" && s.Parent == "State" && s.ParentOffset > 0 {
						found = true
					}
				}
				if !found {
					t.Errorf("missing member %s: %+v", name, r.Symbols)
				}
			}
		})
	}
}
