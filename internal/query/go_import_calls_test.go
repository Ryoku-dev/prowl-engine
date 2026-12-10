package query

import (
	"strings"
	"testing"
)

func TestGoImportCallLines(t *testing.T) {
	source := `package p
import (
 target "example.com/project/service"
 other "example.com/other/service"
)
func run() {
 target.Save()
 other.Save()
 (target.Save[int])()
 // target.Save()
 text := "target.Save()"
 _ = text
 { target := struct{ Save func() }{}; target.Save() }
}
`
	got, ok := goImportCallLines(source, "Save", "example.com/project/service")
	if !ok || len(got) != 2 || !got[7] || !got[9] {
		t.Fatalf("got %v, ok=%v", got, ok)
	}
}

func TestGoImportCallLinesRequiresCompleteAndKnownSource(t *testing.T) {
	for _, tc := range []struct{ source, symbol, path string }{
		{"package p\nfunc f( {", "Save", "x"},
		{"package p", "save", "x"},
		{"package p", "Save", ""},
	} {
		if _, ok := goImportCallLines(tc.source, tc.symbol, tc.path); ok {
			t.Errorf("expected uncertainty for %+v", tc)
		}
	}
	got, ok := goImportCallLines("package p\nimport \"example.com/something\"\nfunc f(){something.Save()}", "Save", "example.com/something")
	if !ok || len(got) != 0 {
		t.Fatalf("unaliased package name is unknown; got %v, ok=%v", got, ok)
	}
}

func TestGoImportCallLinesUsesIndexedPackageName(t *testing.T) {
	source := `package p
import "example.com/project/version/v2"
func f() {
 custom.Save()
 version.Save()
 { custom := struct { Save func() }{}; custom.Save() }
}`
	got, ok := goImportCallLines(source, "Save", "example.com/project/version/v2", "custom")
	if !ok || len(got) != 1 || !got[4] {
		t.Fatalf("got %v, ok=%v", got, ok)
	}
}

func TestGoImportCallLinesDotImportIsCandidateOnly(t *testing.T) {
	source := `package p
import . "example.com/project/service"
func f() {
 Save()
 { Save := func() {}; Save() }
}`
	got, ok := goImportCallLines(source, "Save", "example.com/project/service")
	if !ok || len(got) != 1 || !got[4] {
		t.Fatalf("got %v, ok=%v", got, ok)
	}
}

func TestGoPackageName(t *testing.T) {
	if got := goPackageName("package actual\nfunc F() {}\n"); got != "actual" {
		t.Fatalf("got %q", got)
	}
	if got := goPackageName("not a package"); got != "" {
		t.Fatalf("malformed file returned %q", got)
	}
}

func TestGoImportCallPositionsSeparateCallsOnSameLine(t *testing.T) {
	source := "package p\nimport target \"example.com/service\"\nfunc f() { other.Save(); target.Save(); _ = \"é\"; target.Save() }\n"
	got, ok := goImportCallPositions(source, "Save", "example.com/service")
	if !ok || len(got) != 2 {
		t.Fatalf("got %v, ok=%v", got, ok)
	}
	line := strings.Split(source, "\n")[2]
	first := strings.Index(line, "target.Save") + len("target.") + 1
	last := strings.LastIndex(line, "target.Save") + len("target.") + 1
	if !got[goCallPosition{Line: 3, Column: first}] || !got[goCallPosition{Line: 3, Column: last}] {
		t.Fatalf("got %v, want byte columns %d and %d", got, first, last)
	}
}
