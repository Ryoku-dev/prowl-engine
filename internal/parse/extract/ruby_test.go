package extract

import "testing"

func TestRubySingletonMethodOwners(t *testing.T) {
	src := "class First\n def self.shared; end\n def Other.foreign; end\nend\nclass Second\n def self.shared; end\nend\n"
	r := mustExtract(t, "ruby", src)
	var owners []string
	for _, symbol := range r.Symbols {
		if symbol.Name == "shared" {
			owners = append(owners, symbol.Parent)
			if symbol.ParentOffset == 0 || symbol.NameOffset == 0 {
				t.Errorf("missing offsets: %+v", symbol)
			}
		}
		if symbol.Name == "foreign" && symbol.Parent == "First" {
			t.Errorf("explicit receiver must not be attributed to lexical class: %+v", symbol)
		}
	}
	if len(owners) != 2 || owners[0] != "First" || owners[1] != "Second" {
		t.Fatalf("owners: %v", owners)
	}
}

func TestRubyRequireOnlyLiteralCalls(t *testing.T) {
	src := "require_relative 'local'\nrequire_relative \"#{dynamic}/partial\"\nother.require_relative 'foreign'\n"
	r := mustExtract(t, "ruby", src)
	edges := edgeRaws(r, "includes_relative")
	if len(edges) != 1 || edges[0] != "local" {
		t.Fatalf("relative require edges: %v", edges)
	}
}

func TestRubyQualifiedClassOwner(t *testing.T) {
	src := "class Outer::Inner\n def locate; end\nend\nmodule Outer::Utilities\n def assist; end\nend\n"
	r := mustExtract(t, "ruby", src)
	var class, method, module, moduleMethod bool
	for _, s := range r.Symbols {
		if s.Name == "Outer::Inner" && s.Kind == "class" {
			class = true
		}
		if s.Name == "locate" && s.Parent == "Outer::Inner" && s.ParentOffset > 0 {
			method = true
		}
		if s.Name == "Outer::Utilities" && s.Kind == "module" {
			module = true
		}
		if s.Name == "assist" && s.Parent == "Outer::Utilities" && s.ParentOffset > 0 {
			moduleMethod = true
		}
	}
	if !class || !method || !module || !moduleMethod {
		t.Fatalf("qualified namespace or owned method missing: %+v", r.Symbols)
	}
}

func TestRubyMethodLexicalOwners(t *testing.T) {
	src := "class First\n def shared; end\n def outer\n  def nested; end\n end\nend\nclass Second\n def shared; end\nend\n"
	r := mustExtract(t, "ruby", src)
	var owners []string
	for _, symbol := range r.Symbols {
		if symbol.Name == "shared" {
			if symbol.ParentOffset == 0 || symbol.NameOffset == 0 {
				t.Errorf("missing offsets: %+v", symbol)
			}
			owners = append(owners, symbol.Parent)
		}
		if symbol.Name == "nested" && symbol.Parent != "" {
			t.Errorf("nested definition has misleading owner: %+v", symbol)
		}
	}
	if len(owners) != 2 || owners[0] != "First" || owners[1] != "Second" {
		t.Fatalf("owners: %v", owners)
	}
}

func TestRubyAttributeMethods(t *testing.T) {
	src := "class Lamp\n attr_reader :brightness\n attr_writer :power\n attr_accessor :name, \"color\"\n other.attr_reader :unrelated\n def work\n attr_reader :local\n end\nend\n"
	r := mustExtract(t, "ruby", src)
	for _, name := range []string{"brightness", "power=", "name", "name=", "color", "color="} {
		found := false
		for _, s := range r.Symbols {
			if s.Name == name && s.Kind == "method" && s.Parent == "Lamp" && s.ParentOffset > 0 {
				found = true
			}
		}
		if !found {
			t.Errorf("missing owned method %s: %+v", name, r.Symbols)
		}
	}
	for _, name := range []string{"brightness=", "power", "unrelated", "local"} {
		if has(symNames(r, "method"), name) {
			t.Errorf("unexpected method %s", name)
		}
	}
}

func TestRubyExtractor(t *testing.T) {
	src := "require_relative 'store'\n" +
		"require 'json'\n" +
		"module Foo\n" +
		"  class Service\n" +
		"    def handle(x)\n" +
		"      return 0 unless x\n" +
		"      if x > 0\n" +
		"        x.times { |i| }\n" +
		"      end\n" +
		"      x > 0 ? 1 : 2\n" +
		"    end\n" +
		"  end\n" +
		"end\n"
	r := mustExtract(t, "ruby", src)

	if !has(symNames(r, "module"), "Foo") {
		t.Fatalf("modules=%v want Foo", symNames(r, "module"))
	}
	if !has(symNames(r, "class"), "Service") {
		t.Fatalf("classes=%v want Service", symNames(r, "class"))
	}
	if !has(symNames(r, "method"), "handle") {
		t.Fatalf("methods=%v want handle", symNames(r, "method"))
	}
	if !has(edgeRaws(r, "includes_relative"), "store") {
		t.Fatalf("requires=%v want store", edgeRaws(r, "includes_relative"))
	}
	// handle: unless_modifier + if + ternary = 3 decisions -> complexity 4.
	for _, s := range r.Symbols {
		if s.Name == "handle" && s.Complexity != 4 {
			t.Errorf("handle complexity = %d, want 4", s.Complexity)
		}
	}
}
