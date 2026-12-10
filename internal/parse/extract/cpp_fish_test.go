package extract

import "testing"

func TestCppIndexesDeclarationsWithoutLocalVariables(t *testing.T) {
	source := `#include "service.h"
namespace app {
struct Entry { int value; };
enum class Mode { Idle, Busy };
using Handler = int;
constexpr int kLimit = 47;
class Service {
public:
  struct Inner { int count; };
  using Token = int;
  void start();
  int port() const { return 1; }
};
class Forward;
typedef struct { int count; } list_t;
int run(int value) { int local = value; return local; }
}
`
	r := mustExtract(t, "cpp", source)
	for _, expected := range []struct{ name, kind string }{{"Entry", "struct"}, {"Inner", "struct"}, {"Mode", "enum"}, {"Handler", "type"}, {"Token", "type"}, {"list_t", "type"}, {"kLimit", "variable"}, {"value", "variable"}, {"start", "method"}, {"port", "method"}, {"run", "function"}} {
		if !has(symNames(r, expected.kind), expected.name) {
			t.Errorf("missing %s %s: %+v", expected.kind, expected.name, r.Symbols)
		}
	}
	for _, symbol := range r.Symbols {
		if symbol.Name == "local" || symbol.Name == "Forward" {
			t.Errorf("indexed local or forward declaration: %+v", symbol)
		}
		if symbol.Name == "value" && symbol.Parent != "Entry" {
			t.Errorf("field lost its parent: %+v", symbol)
		}
		if (symbol.Name == "start" || symbol.Name == "port" || symbol.Name == "Inner" || symbol.Name == "Token") && symbol.Parent != "Service" {
			t.Errorf("method lost its parent: %+v", symbol)
		}
	}
}

func TestCppExtractor(t *testing.T) {
	r := mustExtract(t, "cpp", "#include <vector>\n#include \"widget.h\"\nclass Bar {};\nvoid run() {}\n")
	if !has(symNames(r, "class"), "Bar") {
		t.Fatalf("classes=%v", symNames(r, "class"))
	}
	if !has(symNames(r, "function"), "run") {
		t.Fatalf("functions=%v", symNames(r, "function"))
	}
	inc := edgeRaws(r, "includes")
	if !has(inc, "widget.h") {
		t.Fatalf("includes=%v want widget.h (system <vector> excluded)", inc)
	}
	if has(inc, "vector") {
		t.Fatalf("system include should be excluded: %v", inc)
	}
	if !has(edgeRaws(r, "includes_system"), "vector") {
		t.Fatalf("angle include was not preserved: %+v", r.Edges)
	}
}

func TestFishExtractor(t *testing.T) {
	r := mustExtract(t, "fish", "function greet\n  echo hi\nend\nsource ~/.config/fish/aliases.fish\n")
	if !has(symNames(r, "function"), "greet") {
		t.Fatalf("functions=%v", symNames(r, "function"))
	}
	if !has(edgeRaws(r, "includes"), "~/.config/fish/aliases.fish") {
		t.Fatalf("includes=%v", edgeRaws(r, "includes"))
	}
}
