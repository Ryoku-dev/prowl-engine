package graph

import (
	"path/filepath"
	"testing"

	"github.com/neur0map/prowl/internal/store"
)

func TestResolvePythonAbsoluteImports(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	mk := func(rel string) int64 {
		id, err := s.UpsertFile(store.File{RelPath: rel, Lang: "python", Hash: rel, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	services := mk("myapp/services.py")
	api := mk("myapp/api.py")
	mk("main.py")

	// api imports myapp.services (in-project) and os (stdlib).
	if err := s.ReplaceFileGraph(api, nil, nil, []store.RawEdge{
		{Kind: "includes", Raw: "myapp.services", Line: 1},
		{Kind: "includes", Raw: "os", Line: 2},
	}, nil); err != nil {
		t.Fatal(err)
	}
	// main imports myapp.api.
	mainID, _ := s.FileID("main.py")
	if err := s.ReplaceFileGraph(mainID, nil, nil, []store.RawEdge{
		{Kind: "includes", Raw: "myapp.api", Line: 1},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if err := Resolve(s); err != nil {
		t.Fatal(err)
	}

	// myapp.services resolved to myapp/services.py.
	if in, _ := s.IncomingEdges("file", services, "includes"); len(in) != 1 || in[0].File != "myapp/api.py" {
		t.Fatalf("services incoming = %+v, want one from myapp/api.py", in)
	}
	// Transitive blast radius reaches main.py via api.py.
	dep, _ := s.TransitiveDependents(services)
	var hasMain bool
	for _, d := range dep {
		if d.File == "main.py" {
			hasMain = true
		}
	}
	if !hasMain {
		t.Fatalf("blast of services.py = %+v, want main.py (transitive)", dep)
	}
	// stdlib os stays unresolved.
	dang, _ := s.UnresolvedEdges("includes")
	if len(dang) != 1 || dang[0].Raw != "os" {
		t.Fatalf("unresolved = %+v, want only os", dang)
	}
}

func TestResolvePythonStubAndWindowsSource(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	mk := func(rel string) int64 {
		id, err := s.UpsertFile(store.File{RelPath: rel, Lang: "python", Hash: rel, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	stub := mk("pkg/types.pyi")
	window := mk("pkg/window.pyw")
	packageStub := mk("pkg/service/__init__.pyi")
	srcStub := mk("src/shared.pyi")
	implementation := mk("pkg/both.py")
	shadowedStub := mk("pkg/both.pyi")
	caller := mk("pkg/main.py")
	if err := s.ReplaceFileGraph(caller, nil, nil, []store.RawEdge{
		{Kind: "includes", Raw: "pkg.types", Line: 1},
		{Kind: "includes", Raw: ".window", Line: 2},
		{Kind: "includes", Raw: "pkg.service", Line: 3},
		{Kind: "includes", Raw: "shared", Line: 4},
		{Kind: "includes", Raw: "pkg.both", Line: 5},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := Resolve(s); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{stub, window, packageStub, srcStub, implementation} {
		incoming, err := s.IncomingEdges("file", id, "includes")
		if err != nil || len(incoming) != 1 || incoming[0].File != "pkg/main.py" {
			t.Errorf("file %d incoming=%+v err=%v", id, incoming, err)
		}
	}
	if incoming, err := s.IncomingEdges("file", shadowedStub, "includes"); err != nil || len(incoming) != 0 {
		t.Errorf("stub must not replace Python implementation: incoming=%+v err=%v", incoming, err)
	}
}

func TestResolvePythonRelativeImports(t *testing.T) {
	s, err := store.Open(filepath.Join(t.TempDir(), "i.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	mk := func(rel string) int64 {
		id, err := s.UpsertFile(store.File{RelPath: rel, Lang: "python", Hash: rel, Size: 1, MTime: 1})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	services := mk("myapp/services.py")
	api := mk("myapp/api.py")
	deep := mk("myapp/sub/deep.py")

	// api: from .services import serve (same package)
	if err := s.ReplaceFileGraph(api, nil, nil, []store.RawEdge{{Kind: "includes", Raw: ".services", Line: 1}}, nil); err != nil {
		t.Fatal(err)
	}
	// deep: from ..services import serve (parent package)
	if err := s.ReplaceFileGraph(deep, nil, nil, []store.RawEdge{{Kind: "includes", Raw: "..services", Line: 1}}, nil); err != nil {
		t.Fatal(err)
	}

	if err := Resolve(s); err != nil {
		t.Fatal(err)
	}
	in, _ := s.IncomingEdges("file", services, "includes")
	if len(in) != 2 {
		t.Fatalf("services incoming = %d (%+v), want 2 (from .services and ..services)", len(in), in)
	}
	files := map[string]bool{in[0].File: true, in[1].File: true}
	if !files["myapp/api.py"] || !files["myapp/sub/deep.py"] {
		t.Fatalf("relative imports resolved to %+v, want api.py and sub/deep.py", files)
	}
}
