package query

import (
	"reflect"
	"testing"
)

func TestPythonImportAliasCalls(t *testing.T) {
	for _, tc := range []struct {
		name, caller, target, source string
		want                         map[int][]string
	}{
		{"absolute", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef use():\n    persist()\n", map[int][]string{2: {"persist"}}},
		{"windows script caller", "client.pyw", "pkg/store.py", "from pkg.store import save as persist\npersist()\n", map[int][]string{1: {"persist"}}},
		{"relative", "pkg/client.py", "pkg/store.py", "from .store import save as persist\ndef use():\n    (persist)()\n", map[int][]string{2: {"persist"}}},
		{"parent", "pkg/sub/client.py", "pkg/store.py", "from ..store import save as persist\npersist()\n", map[int][]string{1: {"persist"}}},
		{"multiple aliases same line", "client.py", "pkg/store.py", "from pkg.store import save as a, save as b\na(); b()\n", map[int][]string{1: {"a", "b"}}},
		{"wrong module", "client.py", "pkg/store.py", "from other.store import save as persist\npersist()\n", nil},
		{"ordinary reads", "client.py", "pkg/store.py", "from pkg.store import save as persist\nprint(persist)\nalias = persist\nvalues = [persist]\npersist()\n", map[int][]string{4: {"persist"}}},
		{"shadowed for target", "client.py", "pkg/store.py", "from pkg.store import save as persist\nfor persist in values:\n    persist()\n", nil},
		{"shadowed walrus", "client.py", "pkg/store.py", "from pkg.store import save as persist\nif (persist := other):\n    persist()\n", nil},
		{"shadowed nested destructuring", "client.py", "pkg/store.py", "from pkg.store import save as persist\n(persist, item) = values\npersist()\n", nil},
		{"shadowed import", "client.py", "pkg/store.py", "from pkg.store import save as persist\nfrom other import thing as persist\npersist()\n", nil},
		{"unrelated function parameter", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef shadow(persist):\n    persist()\ndef use():\n    persist()\npersist()\n", map[int][]string{4: {"persist"}, 5: {"persist"}}},
		{"nested assignment shadows only its scope", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef outer():\n    persist()\n    def inner():\n        persist = other\n        persist()\n    persist()\n", map[int][]string{2: {"persist"}, 6: {"persist"}}},
		{"outer assignment shadows nested closure", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef outer():\n    persist = other\n    def inner():\n        persist()\npersist()\n", map[int][]string{5: {"persist"}}},
		{"class binding does not shadow method globals", "client.py", "pkg/store.py", "from pkg.store import save as persist\nclass C:\n    persist = other\n    def method(self):\n        persist()\npersist()\n", map[int][]string{4: {"persist"}, 5: {"persist"}}},
		{"global declaration remains conservative", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef f():\n    global persist\n    persist = other\npersist()\n", nil},
		{"comprehension binding remains local", "client.py", "pkg/store.py", "from pkg.store import save as persist\nresult = [persist() for persist in values]\npersist()\n", map[int][]string{2: {"persist"}}},
		{"comprehension outer iterable evaluates outside scope", "client.py", "pkg/store.py", "from pkg.store import save as persist\nresult = [persist() for persist in persist()]\n", map[int][]string{1: {"persist"}}},
		{"attribute assignment does not rebind import", "client.py", "pkg/store.py", "from pkg.store import save as persist\nobj.persist = other\npersist()\n", map[int][]string{2: {"persist"}}},
		{"shadowed parameter", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef f(persist):\n    persist()\n", nil},
		{"function default evaluates outside function scope", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef f(persist=persist()):\n    persist()\n", map[int][]string{1: {"persist"}}},
		{"lambda default evaluates outside lambda scope", "client.py", "pkg/store.py", "from pkg.store import save as persist\nf = lambda persist=persist(): persist()\n", map[int][]string{1: {"persist"}}},
		{"class bases evaluate outside class scope", "client.py", "pkg/store.py", "from pkg.store import save as persist\nclass C(persist()):\n    persist = other\n", map[int][]string{1: {"persist"}}},
		{"shadowed assignment", "client.py", "pkg/store.py", "from pkg.store import save as persist\npersist = other\npersist()\n", nil},
		{"string and comment", "client.py", "pkg/store.py", "from pkg.store import save as persist\n# persist()\ntext = 'persist()'\n", nil},
		{"invalid", "client.py", "pkg/store.py", "from pkg.store import save as persist\ndef f(:\n persist()", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := pythonImportAliasCalls(tc.caller, tc.source, tc.target, "save")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestPythonImportAliasCallPositionsExcludesOnlyShadowedCallOnSameLine(t *testing.T) {
	source := "from pkg.store import save as persist\npersist(); (lambda persist: persist())(other); persist()\n"
	got := pythonImportAliasCallPositions("client.py", source, "pkg/store.py", "save")
	want := map[string]map[int]map[int]bool{"persist": {1: {1: true, 48: true}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestPythonImportAliasCallPositionsUseByteColumns(t *testing.T) {
	source := "from pkg.store import save as persist\n\"🐍\"; persist()\n"
	got := pythonImportAliasCallPositions("client.py", source, "pkg/store.py", "save")
	want := map[string]map[int]map[int]bool{"persist": {1: {9: true}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
