package extract

import "testing"

func TestRustEnumVariants(t *testing.T) {
	r := mustExtract(t, "rust", `enum State { Idle, Failed(String), Waiting { seconds: u32 } }`)
	for _, name := range []string{"Idle", "Failed", "Waiting"} {
		found := false
		for _, symbol := range r.Symbols {
			if symbol.Name == name && symbol.Kind == "enum_member" && symbol.Parent == "State" && symbol.ParentOffset > 0 {
				found = true
			}
		}
		if !found {
			t.Errorf("missing variant %s: %+v", name, r.Symbols)
		}
	}
}

func TestRustExtractor(t *testing.T) {
	src := "use std::collections::HashMap;\n\n" +
		"pub struct Server { name: String }\n" +
		"pub enum State { On, Off }\n" +
		"pub trait Run { fn run(&self); }\n" +
		"type Id = u64;\n" +
		"impl Server { pub fn new() -> Self { Server { name: String::new() } } }\n" +
		"pub fn main() {}\n"
	r := mustExtract(t, "rust", src)

	if !has(symNames(r, "struct"), "Server") {
		t.Fatalf("structs=%v want Server", symNames(r, "struct"))
	}
	if !has(symNames(r, "enum"), "State") {
		t.Fatalf("enums=%v want State", symNames(r, "enum"))
	}
	if !has(symNames(r, "trait"), "Run") {
		t.Fatalf("traits=%v want Run", symNames(r, "trait"))
	}
	if !has(symNames(r, "type"), "Id") {
		t.Fatalf("types=%v want Id", symNames(r, "type"))
	}
	if !has(symNames(r, "function"), "new") || !has(symNames(r, "function"), "main") {
		t.Fatalf("functions=%v want new and main", symNames(r, "function"))
	}
	if !has(edgeRaws(r, "includes"), "std::collections::HashMap") {
		t.Fatalf("imports=%v want std::collections::HashMap", edgeRaws(r, "includes"))
	}
}

func TestRustTraitMethodDeclarations(t *testing.T) {
	r := mustExtract(t, "rust", `trait Reader {
    fn read(&self) -> usize;
    fn fallback(&self) -> usize { 0 }
}`)
	for _, name := range []string{"read", "fallback"} {
		if !has(symNames(r, "function"), name) {
			t.Errorf("missing trait method %s: %+v", name, r.Symbols)
		}
	}
}

func TestRustStructFields(t *testing.T) {
	r := mustExtract(t, "rust", `struct Cache { limit: usize, pub enabled: bool }
struct Pair(usize, usize);`)
	for _, name := range []string{"limit", "enabled"} {
		found := false
		for _, symbol := range r.Symbols {
			if symbol.Name == name && symbol.Kind == "field" && symbol.Parent == "Cache" {
				found = true
			}
		}
		if !found {
			t.Errorf("missing struct field %s: %+v", name, r.Symbols)
		}
	}
}
