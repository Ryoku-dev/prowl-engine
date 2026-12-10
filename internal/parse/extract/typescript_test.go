package extract

import "testing"

func TestTypeScriptExtractor(t *testing.T) {
	src := "import { useState } from \"react\";\n\n" +
		"export interface User { id: number }\n" +
		"export type ID = string;\n" +
		"export enum Role { Admin, User }\n" +
		"export class Service { run(): void {} }\n" +
		"export function make(): Service { return new Service(); }\n" +
		"export const App = () => null;\n"
	for _, lang := range []string{"typescript", "tsx"} {
		r := mustExtract(t, lang, src)
		if !has(symNames(r, "interface"), "User") {
			t.Fatalf("%s interfaces=%v want User", lang, symNames(r, "interface"))
		}
		if !has(symNames(r, "type"), "ID") {
			t.Fatalf("%s types=%v want ID", lang, symNames(r, "type"))
		}
		if !has(symNames(r, "enum"), "Role") {
			t.Fatalf("%s enums=%v want Role", lang, symNames(r, "enum"))
		}
		if !has(symNames(r, "class"), "Service") {
			t.Fatalf("%s classes=%v want Service", lang, symNames(r, "class"))
		}
		if !has(symNames(r, "function"), "make") || !has(symNames(r, "function"), "App") {
			t.Fatalf("%s functions=%v want make and App (arrow const)", lang, symNames(r, "function"))
		}
		if !has(edgeRaws(r, "includes"), "react") {
			t.Fatalf("%s imports=%v want react", lang, edgeRaws(r, "includes"))
		}
	}

	// The tsx grammar also parses JSX, where plain TypeScript would not.
	r := mustExtract(t, "tsx", "export const Btn = () => <button>hi</button>;\n")
	if !has(symNames(r, "function"), "Btn") {
		t.Fatalf("tsx JSX component not found: %v", symNames(r, "function"))
	}
}

func TestTypeScriptDeclarationMembers(t *testing.T) {
	src := `export declare class Client {
  readonly limit: number;
  run(input: string): void;
}

export interface Options {
  retries?: number;
  start(): void;
}
declare namespace API {
  const VERSION: string;
}
function local() { const ignored = 1; }
`
	for _, lang := range []string{"typescript", "tsx"} {
		r := mustExtract(t, lang, src)
		for kind, names := range map[string][]string{"method": {"run", "start"}, "property": {"limit", "retries"}, "variable": {"VERSION"}} {
			for _, name := range names {
				if !has(symNames(r, kind), name) {
					t.Errorf("%s %s missing %s: %v", lang, kind, name, symNames(r, kind))
				}
			}
		}
		if has(symNames(r, "variable"), "ignored") {
			t.Errorf("%s indexed a function local", lang)
		}
	}
}

func TestTypeScriptMemberOwners(t *testing.T) {
	src := `class Outer { value = 1; run() {} }
class Inner { value = 2; run() {} }
interface Options { value: number; run(): void; }
namespace API { export const VERSION = 1; }
namespace Other { export const VERSION = 2; }
namespace Patterns { export const { first: renamed, nested: [second] } = input; }
function local() { const { ignored } = input; }
`
	for _, lang := range []string{"typescript", "tsx"} {
		r := mustExtract(t, lang, src)
		got := map[string]int{}
		for _, s := range r.Symbols {
			if s.Parent != "" {
				got[s.Parent+"."+s.Name]++
				if s.ParentOffset == 0 || s.NameOffset == 0 {
					t.Errorf("%s missing offsets for %+v", lang, s)
				}
			}
		}
		for _, want := range []string{"Outer.value", "Outer.run", "Inner.value", "Inner.run", "Options.value", "Options.run", "API.VERSION", "Other.VERSION", "Patterns.renamed", "Patterns.second"} {
			if got[want] != 1 {
				t.Errorf("%s %s: got %d", lang, want, got[want])
			}
		}
		if has(symNames(r, "variable"), "ignored") || has(symNames(r, "variable"), "first") {
			t.Errorf("%s indexed a local or destructuring source name", lang)
		}
	}
}
