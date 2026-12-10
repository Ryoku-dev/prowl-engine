package gomod

import "testing"

func TestParseReplacements(t *testing.T) {
	got, ok := ParseReplacements([]byte("module example.com/root\nreplace example.com/a => ./a // local\nreplace (\n example.com/b v1.2.3 => example.net/b v1.3.0\n \"example.com/c\" => \"../c\"\n)\n"))
	if !ok || len(got) != 3 || got[0].NewPath != "./a" || got[1].OldVersion != "v1.2.3" || got[1].NewVersion != "v1.3.0" || got[2].NewPath != "../c" {
		t.Fatalf("got %#v, %v", got, ok)
	}
	for _, text := range []string{"replace (\nexample.com/a => ./x\n", "replace example.com/a =>\n", "replace example.com/a => ./x extra extra\n", "replace example.com/a => \"unterminated\n"} {
		if _, ok := ParseReplacements([]byte(text)); ok {
			t.Errorf("accepted malformed %q", text)
		}
	}
}

func TestLocalReplacementUsesDirectiveBase(t *testing.T) {
	modules := Modules{".": "example.com/root", "nested": "example.com/nested", "fork": "example.com/fork"}
	replacement := Replacement{OldPath: "example.com/old", NewPath: "./fork", Active: true, BaseDir: ".", BaseKnown: true}
	got, ok := modules.ImportDirForCaller("nested/app.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{replacement}})
	if !ok || got != "fork/pkg" {
		t.Fatalf("workspace-relative replacement = %q, %v", got, ok)
	}
	replacement.NewPath = "../outside"
	if got, ok := modules.ImportDirForCaller("nested/app.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{replacement}}); ok {
		t.Fatalf("outside-root replacement resolved to %q", got)
	}
}

func TestImportDirForCaller(t *testing.T) {
	modules := Modules{".": "example.com/root", "fork": "example.com/fork", "fork/nested": "example.com/nested", "independent": "example.com/other"}
	local := Replacement{OldPath: "example.com/old", NewPath: "./fork", Active: true, BaseDir: ".", BaseKnown: true}
	for _, tc := range []struct {
		name, caller, imp string
		ctx               ImportContext
		want              string
		ok                bool
	}{
		{"same module", "app/a.go", "example.com/root/pkg", ImportContext{Complete: true}, "pkg", true},
		{"unknown workspace", "app/a.go", "example.com/root/pkg", ImportContext{}, "", false},
		{"other module", "app/a.go", "example.com/other/pkg", ImportContext{Complete: true}, "", false},
		{"local replacement", "app/a.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{local}}, "fork/pkg", true},
		{"nested boundary", "app/a.go", "example.com/old/nested/pkg", ImportContext{Complete: true, Replacements: []Replacement{local}}, "", false},
		{"external replacement", "app/a.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{{OldPath: "example.com/old", NewPath: "example.net/fork", NewVersion: "v1.0.0", Active: true}}}, "", false},
		{"unselected", "app/a.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{{OldPath: "example.com/old", NewPath: "./fork", BaseDir: ".", BaseKnown: true}}}, "", false},
		{"unknown base", "app/a.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{{OldPath: "example.com/old", NewPath: "./fork", Active: true}}}, "", false},
		{"duplicate match", "app/a.go", "example.com/old/pkg", ImportContext{Complete: true, Replacements: []Replacement{local, local}}, "", false},
		{"not prefix", "app/a.go", "example.com/older/pkg", ImportContext{Complete: true, Replacements: []Replacement{local}}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := modules.ImportDirForCaller(tc.caller, tc.imp, tc.ctx)
			if got != tc.want || ok != tc.ok {
				t.Fatalf("got %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}
