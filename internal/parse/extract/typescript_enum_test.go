package extract

import "testing"

func TestTypeScriptEnumMembers(t *testing.T) {
	for _, lang := range []string{"typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			r := mustExtract(t, lang, `enum Status { Idle, Ready = 2, Failed = "failed" }`)
			for _, name := range []string{"Idle", "Ready", "Failed"} {
				found := false
				for _, s := range r.Symbols {
					if s.Name == name && s.Kind == "enum_member" && s.Parent == "Status" && s.ParentOffset > 0 {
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
