package extract

import "testing"

func TestGoExtractor(t *testing.T) {
	src := "package srv\n\n" +
		"import (\n\t\"fmt\"\n\t\"github.com/x/y/store\"\n)\n\n" +
		"type Server struct{ name string }\n\n" +
		"func New() *Server { return &Server{} }\n\n" +
		"func (s *Server) Run() error { fmt.Println(s.name); return nil }\n"
	r := mustExtract(t, "go", src)

	if !has(symNames(r, "type"), "Server") {
		t.Fatalf("types=%v want Server", symNames(r, "type"))
	}
	if !has(symNames(r, "function"), "New") {
		t.Fatalf("functions=%v want New", symNames(r, "function"))
	}
	if !has(symNames(r, "method"), "Run") {
		t.Fatalf("methods=%v want Run", symNames(r, "method"))
	}
	inc := edgeRaws(r, "includes")
	if !has(inc, "fmt") || !has(inc, "github.com/x/y/store") {
		t.Fatalf("imports=%v want fmt and github.com/x/y/store", inc)
	}
}

func TestGoExtractorPackageValues(t *testing.T) {
	src := `package sample
const NightjarCacheLimit = 73
const (
 Alpha, Beta = 1, 2
 Gamma = 3
)
var Enabled = true
var (
 First, Second = 1, 2
)
func local() { const Hidden = 1; var localVar = Hidden; _ = localVar }
`
	r := mustExtract(t, "go", src)
	for _, name := range []string{"NightjarCacheLimit", "Alpha", "Beta", "Gamma"} {
		if !has(symNames(r, "constant"), name) {
			t.Errorf("missing constant %s: %+v", name, r.Symbols)
		}
	}
	for _, name := range []string{"Enabled", "First", "Second"} {
		if !has(symNames(r, "variable"), name) {
			t.Errorf("missing variable %s: %+v", name, r.Symbols)
		}
	}
	if has(symNames(r, "constant"), "Hidden") || has(symNames(r, "variable"), "localVar") {
		t.Fatal("local values must not be indexed as package symbols")
	}
}
