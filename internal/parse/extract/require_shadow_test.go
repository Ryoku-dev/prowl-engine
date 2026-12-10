package extract

import "testing"

func TestRequireParameterShadow(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			src := "require('./real'); function f(require) { require('./fake'); } const g = (require) => require('./also-fake'); function h(other) { require('./real-too'); } function d({ require }) { require('./destructured'); } function defaults(require = require('./default')) { require('./body'); }"
			edges := edgeRaws(mustExtract(t, lang, src), "includes")
			for _, want := range []string{"./real", "./real-too"} {
				if !has(edges, want) {
					t.Errorf("missing %s: %v", want, edges)
				}
			}
			for _, unwanted := range []string{"./fake", "./also-fake", "./destructured", "./default", "./body"} {
				if has(edges, unwanted) {
					t.Errorf("shadowed require produced %s: %v", unwanted, edges)
				}
			}
		})
	}
}

func TestRequireDeclarationShadow(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			src := `require('./top');
function lexical() { require('./let'); let require = custom; }
function hoist() { require('./var'); if (ok) { var require = custom; } }
function outside() { { let require = custom; require('./inner'); } require('./outer'); }
function nested() { function child() { var require = custom; } require('./parent'); }
function declaration() { require('./function'); function require() {} }
function initializer(arg = require('./initializer')) { var require; }
function switches(x) { switch (require('./discriminant')) { case 1: require('./switch'); break; default: let require = loader; } require('./after-switch'); }
const f = function require() { require('./named-function'); }; const C = class require { method() { require('./named-class'); } }; require('./after-named');
function loops() { for (let require of things) { require('./loop'); } for (let require = 0; ok; ) { require('./loop2'); } require('./after-loop'); try {} catch (require) { require('./catch'); } require('./after-catch'); }
`
			edges := edgeRaws(mustExtract(t, lang, src), "includes")
			for _, want := range []string{"./top", "./outer", "./parent", "./initializer", "./after-named", "./after-loop", "./after-catch", "./after-switch", "./discriminant"} {
				if !has(edges, want) {
					t.Errorf("missing %s: %v", want, edges)
				}
			}
			for _, unwanted := range []string{"./let", "./var", "./inner", "./function", "./loop", "./loop2", "./catch", "./named-function", "./named-class", "./switch"} {
				if has(edges, unwanted) {
					t.Errorf("shadowed require produced %s: %v", unwanted, edges)
				}
			}
		})
	}
}

func TestRequireImportShadow(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		t.Run(lang, func(t *testing.T) {
			edges := edgeRaws(mustExtract(t, lang, "import { loader as require } from './loader'; require('./fake');"), "includes")
			if !has(edges, "./loader") || has(edges, "./fake") {
				t.Fatalf("imports: %v", edges)
			}
		})
	}
}

func TestRequireTypeOnlyImportsDoNotShadow(t *testing.T) {
	for _, lang := range []string{"typescript", "tsx"} {
		for _, src := range []string{"import type { require } from './types'; require('./real');", "import /* comment */ type { require } from './types'; require('./real');", "import { type require } from './types'; require('./real');", "import { type /* comment */ require } from './types'; require('./real');"} {
			edges := edgeRaws(mustExtract(t, lang, src), "includes")
			if !has(edges, "./real") {
				t.Errorf("%s: type-only import hid require edge: %v", lang, edges)
			}
		}
	}
}

func TestRequireImportNamedTypeStillShadows(t *testing.T) {
	for _, lang := range []string{"javascript", "typescript", "tsx"} {
		edges := edgeRaws(mustExtract(t, lang, "import { type as require } from './loader'; require('./fake');"), "includes")
		if has(edges, "./fake") {
			t.Errorf("%s: runtime import did not shadow require: %v", lang, edges)
		}
	}
}
