package extract

import "testing"

func TestModuleValues(t *testing.T) {
	for _, tc := range []struct {
		lang, source string
		values       []string
		absent       string
	}{
		{"python", "LIMIT = 73\nCAP: int = 3\nONE, TWO = 1, 2\ndef f():\n    local = 1\n", []string{"LIMIT", "CAP", "ONE", "TWO"}, "local"},
		{"rust", "const LIMIT: usize = 73; static FLAG: bool = true; fn f() { let local = 1; }", []string{"LIMIT", "FLAG"}, "local"},
		{"javascript", "let pending; export let queued; const {plain, item: renamed} = obj; let [first, second] = arr; function f() { let local; }", []string{"pending", "queued", "plain", "renamed", "first", "second"}, "local"},
		{"typescript", "let pending: number; export let queued: number; function f() { let local: number; }", []string{"pending", "queued"}, "local"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			r := mustExtract(t, tc.lang, tc.source)
			for _, name := range tc.values {
				found := false
				for _, s := range r.Symbols {
					if s.Name == name {
						found = true
					}
				}
				if !found {
					t.Errorf("missing %s: %+v", name, r.Symbols)
				}
			}
			for _, s := range r.Symbols {
				if s.Name == tc.absent {
					t.Errorf("indexed local %s", s.Name)
				}
			}
		})
	}
}

func TestPythonModuleControlFlowValues(t *testing.T) {
	source := "if True:\n    CONDITIONAL = 1\n    for ITEM in []:\n        NESTED = 2\nwith open('x') as HANDLE:\n    pass\ntry:\n    OK = 3\nexcept Exception:\n    FAILED = 4\nclass Example:\n    CLASS_ONLY = 5\n    with open('x') as CLASS_HANDLE:\n        pass\n    def method(self):\n        METHOD_ONLY = 6\ndef f():\n    FUNCTION_ONLY = 7\n"
	r := mustExtract(t, "python", source)
	for _, name := range []string{"CONDITIONAL", "ITEM", "NESTED", "HANDLE", "OK", "FAILED"} {
		if !has(symNames(r, "variable"), name) {
			t.Errorf("missing %s: %+v", name, r.Symbols)
		}
	}
	for _, name := range []string{"METHOD_ONLY", "FUNCTION_ONLY"} {
		if has(symNames(r, "variable"), name) {
			t.Errorf("unexpected local %s", name)
		}
	}
}

func TestPythonClassValuesHaveOwners(t *testing.T) {
	source := "class First:\n    LIMIT = 73\n    A, B = (1, 2)\n    if True:\n        CONDITIONAL = 3\n    def method(self):\n        LOCAL = 4\n        self.instance = 5\n    class Nested:\n        LIMIT = 7\nclass Second:\n    LIMIT = 9\n"
	r := mustExtract(t, "python", source)
	want := map[string]map[string]int{"LIMIT": {"First": 1, "Nested": 1, "Second": 1}, "A": {"First": 1}, "B": {"First": 1}, "CONDITIONAL": {"First": 1}}
	for _, s := range r.Symbols {
		if s.Kind != "variable" {
			continue
		}
		if s.Name == "LOCAL" || s.Name == "instance" {
			t.Errorf("indexed non-class binding: %+v", s)
		}
		if owners, ok := want[s.Name]; ok {
			owners[s.Parent]--
		}
	}
	for name, owners := range want {
		for owner, count := range owners {
			if count != 0 {
				t.Errorf("%s owner %s count mismatch %d; symbols: %+v", name, owner, count, r.Symbols)
			}
		}
	}
}

func TestUnderscoreIsModuleValue(t *testing.T) {
	for _, tc := range []struct{ lang, source string }{{"python", "_ = 1\n"}, {"javascript", "const { x: _ } = data;"}, {"typescript", "const { x: _ } = data;"}} {
		t.Run(tc.lang, func(t *testing.T) {
			r := mustExtract(t, tc.lang, tc.source)
			if !has(symNames(r, "variable"), "_") {
				t.Fatalf("missing underscore: %+v", r.Symbols)
			}
		})
	}
}
