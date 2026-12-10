package query

import (
	"reflect"
	"strings"
	"testing"
)

func TestJSImportAliases(t *testing.T) {
	for _, tc := range []struct {
		file, src, symbolFile string
		want                  []string
	}{
		{"src/client.ts", `import { Save as persist } from "./store";`, "src/store.ts", []string{"persist"}},
		{"src/client.ts", `import { Save as persist } from "./store.js";`, "src/store.ts", []string{"persist"}},
		{"src/client.mts", `import { Save as persist } from "./store.mjs";`, "src/store.mts", []string{"persist"}},
		{"src/client.cts", `import { Save as persist } from "./store.cjs";`, "src/store.cts", []string{"persist"}},
		{"src/client.mts", `import { Save as persist } from "./store";`, "src/store.mts", []string{"persist"}},
		{"src/client.js", `import { Save as persist } from "./store";`, "src/other.js", nil},
		{"src/client.js", `import { Save as persist } from "pkg";`, "src/pkg.js", nil},
		{"src/client.ts", `import { Other as Save } from "./store";`, "src/store.ts", nil},
		{"src/client.ts", `import type { Save as persist } from "./store";`, "src/store.ts", nil},
		{"src/client.ts", `import { type Save as persist } from "./store";`, "src/store.ts", nil},
		{"src/client.ts", `// import { Save as persist } from './store';`, "src/store.ts", nil},
		{"src/client.ts", `const s = "import { Save as persist } from './store'";`, "src/store.ts", nil},
		{"src/client.ts", `import { Save as persist } from "./store";\nfunction broken(`, "src/store.ts", []string{"persist"}},
	} {
		if got := jsImportAliases(tc.file, tc.src, tc.symbolFile, "Save"); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v want %v", tc.src, got, tc.want)
		}
	}
}

func TestAliasCallsExcludeMemberCalls(t *testing.T) {
	lines, ok := syntaxAliasCallLines("client.ts", `import { Save as persist } from "./store";
other.persist();
(persist)();`, "persist")
	if !ok || lines[1] || !lines[2] {
		t.Fatalf("unexpected alias call lines: %v, parsed=%v", lines, ok)
	}
}

func TestJSShadowedAliasParameterCalls(t *testing.T) {
	src := `import { Save as persist } from "./store";
persist();
function different(persist) { persist(); }
function same() { persist(); }
const arrow = (persist: () => void) => persist();
const plain = persist => persist();
function useDefault(value = persist) { persist(); }
function useType(value: persist) { persist(); }
function useDestructuredDefault({ value = persist }) { persist(); }
persist(); function sameLine(persist) { persist(); }
function useComputed({ [persist]: value }) { persist(); }
`
	got := jsShadowedParameterCallPositions("src/client.ts", src, "persist")
	want := map[int]map[int]bool{}
	for _, i := range []int{2, 4, 5, 9} {
		line := strings.Split(src, "\n")[i]
		want[i+1] = map[int]bool{strings.LastIndex(line, "persist()") + 1: true}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestJSNamedReexports(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want []string
	}{
		{`export { Save } from "./store";`, []string{"Save"}},
		{`export * from "./store";`, []string{"Save"}},
		{`export * as namespace from "./store";`, nil},
		{`export type * from "./store";`, nil},
		{`export * from "./other";`, nil},
		{`export { Save as persist, Save as backup } from "./store";`, []string{"persist", "backup"}},
		{`export { Other as Save } from "./store";`, nil},
		{`export { Save as persist } from "./other";`, nil},
		{`export type { Save as persist } from "./store";`, nil},
		{`export { type Save as persist } from "./store";`, nil},
		{`export { Save as persist };`, nil},
		{`// export { Save as persist } from "./store";`, nil},
	} {
		if got := jsNamedReexports("src/barrel.ts", tc.src, "src/store.ts", "Save"); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v want %v", tc.src, got, tc.want)
		}
	}
}

func TestJSImportBindingsIncludesUnaliased(t *testing.T) {
	got := jsImportBindings("src/client.ts", `import { Save, Save as persist } from "./barrel";`, "src/barrel.ts", "Save")
	if want := []string{"Save", "persist"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestJSWildcardDoesNotReexportDefault(t *testing.T) {
	if got := jsNamedReexports("src/barrel.ts", `export * from "./store";`, "src/store.ts", "default"); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestJSShadowedLocalAliasCalls(t *testing.T) {
	src := `import { Save as persist } from "./store";
persist();
function a() { persist(); const persist = () => {}; persist(); }
function b() { if (true) { var persist = () => {}; } persist(); }
function c() { { let persist = () => {}; persist(); } persist(); }
function d() { function persist() {} persist(); }
function e() { { const { persist } = other; persist(); } persist(); }
function f() { { let other = persist; other(); } persist(); }
function g() { for (var persist of list) {} persist(); }
`
	got := jsShadowedParameterCallPositions("src/client.ts", src, "persist")
	want := map[int]map[int]bool{}
	lines := strings.Split(src, "\n")
	for _, idx := range []int{2, 3, 4, 5, 6, 8} {
		line := lines[idx]
		want[idx+1] = map[int]bool{}
		from := 0
		for {
			pos := strings.Index(line[from:], "persist()")
			if pos < 0 {
				break
			}
			pos += from
			if idx == 5 && pos == strings.Index(line, "persist()") {
				from = pos + len("persist()")
				continue
			}
			if idx != 4 && idx != 6 || pos == strings.Index(line, "persist()") {
				want[idx+1][pos+1] = true
			}
			from = pos + len("persist()")
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestJSWildcardReexportModules(t *testing.T) {
	src := `export * from "./one";
 export * as ns from "./two";
 export type * from "./types";
 export { Save } from "./named";
 export * from "package";
 export * from '../three';`
	got := jsWildcardReexportModules("barrel.ts", src)
	want := []string{"./one", "../three"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestJSShadowedCatchAndLoopBindings(t *testing.T) {
	src := `import { Save as persist } from "./store";
try {} catch (persist) { persist(); } persist();
for (let persist of list) { persist(); } persist();
const fn = function persist() { persist(); }; persist();
`
	got := jsShadowedParameterCallPositions("src/client.ts", src, "persist")
	want := map[int]map[int]bool{}
	for _, idx := range []int{1, 2, 3} {
		line := strings.Split(src, "\n")[idx]
		pos := strings.Index(line, "persist();")
		want[idx+1] = map[int]bool{pos + 1: true}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestJSShadowedSwitchCaseBinding(t *testing.T) {
	src := `import { Save as persist } from "./store";
switch (persist()) {
  case 1: persist(); break;
  case 2: let persist = () => {}; persist();
}
persist();
`
	got := jsShadowedParameterCallPositions("src/client.ts", src, "persist")
	want := map[int]map[int]bool{3: {11: true}, 4: {35: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestJSStaticBlockVarDoesNotShadowOuterFunction(t *testing.T) {
	src := `import { Save as persist } from "./store";
function run() {
  class Example { static { var persist = () => {}; persist(); } }
  persist();
}
`
	got := jsShadowedParameterCallPositions("src/client.js", src, "persist")
	want := map[int]map[int]bool{3: {52: true}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
