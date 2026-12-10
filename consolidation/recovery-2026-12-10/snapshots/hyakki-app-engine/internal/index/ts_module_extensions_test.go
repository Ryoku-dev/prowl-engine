package index

import (
	"github.com/neur0map/prowl/internal/query"
	"os"
	"path/filepath"
	"testing"
)

func TestTypeScriptModuleExtensionsContributeToImpact(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{"service.mts": "export function beacon() {}\n", "main.mts": "import { beacon } from './service.mjs';\nbeacon();\n", "worker.cts": "export function work() {}\n", "consumer.cts": "import { work } from './worker.cjs';\nwork();\n"} {
		if e := os.WriteFile(filepath.Join(root, name), []byte(src), 0644); e != nil {
			t.Fatal(e)
		}
	}
	s := openStore(t)
	if _, e := Index(s, root, nil); e != nil {
		t.Fatal(e)
	}
	for target, want := range map[string]string{"service.mts": "main.mts", "worker.cts": "consumer.cts"} {
		hits, e := query.New(s).BlastRadius(target)
		if e != nil {
			t.Fatal(e)
		}
		found := false
		for _, h := range hits {
			if h.File == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: missing %s in %+v", target, want, hits)
		}
	}
}

func TestTypeScriptModuleExtensionsResolveAliasesAndWorkspacePackages(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"tsconfig.json":                `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["src/*"]}}}`,
		"src/service.mts":              "export function marker() {}\n",
		"src/service.ts":               "export function distractor() {}\n",
		"app/main.mts":                 "import { marker } from '@/service.mjs';\nmarker();\n",
		"packages/core/package.json":   `{"name":"@work/core"}`,
		"packages/core/src/worker.cts": "export function work() {}\n",
		"packages/core/src/worker.ts":  "export function distractor() {}\n",
		"app/consumer.cts":             "import { work } from '@work/core/worker.cjs';\nwork();\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{"src/service.mts": "app/main.mts", "packages/core/src/worker.cts": "app/consumer.cts"} {
		hits, err := query.New(s).BlastRadius(target)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, h := range hits {
			if h.File == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s missing %s in %+v", target, want, hits)
		}
	}
}

func TestTypeScriptExplicitModuleExtensionsDoNotResolveWrongSourceKind(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"tsconfig.json":   `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["src/*"]}}}`,
		"src/relative.ts": "export const value = 1;\n", "src/relative-client.mts": "import { value } from './relative.mjs';\n",
		"src/alias.ts": "export const value = 1;\n", "src/alias-client.mts": "import { value } from '@/alias.mjs';\n",
		"packages/core/package.json":  `{"name":"@work/core"}`,
		"packages/core/src/worker.ts": "export const value = 1;\n", "app/main.cts": "import { value } from '@work/core/worker.cjs';\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for target, client := range map[string]string{"src/relative.ts": "src/relative-client.mts", "src/alias.ts": "src/alias-client.mts", "packages/core/src/worker.ts": "app/main.cts"} {
		hits, err := query.New(s).BlastRadius(target)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range hits {
			if h.File == client {
				t.Errorf("%s incorrectly depends on %s", client, target)
			}
		}
	}
}

func TestJavaScriptExplicitModuleImportsPreferRuntimeFiles(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{
		"tsconfig.json":   `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["src/*"]}}}`,
		"src/service.mjs": "export const marker = 1;\n", "src/service.mts": "export const marker = 2;\n",
		"app/main.mjs":                 "import { marker } from '@/service.mjs';\n",
		"packages/core/package.json":   `{"name":"@work/core"}`,
		"packages/core/src/worker.cjs": "exports.marker = 1;\n", "packages/core/src/worker.cts": "export const marker = 2;\n",
		"app/consumer.cjs": "import { marker } from '@work/core/worker.cjs';\n",
	} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for target, client := range map[string]string{"src/service.mjs": "app/main.mjs", "packages/core/src/worker.cjs": "app/consumer.cjs"} {
		hits, err := query.New(s).BlastRadius(target)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, h := range hits {
			if h.File == client {
				found = true
			}
		}
		if !found {
			t.Errorf("%s missing %s in %+v", target, client, hits)
		}
	}
}

func TestTypeScriptRelativeJSImportsPreferTypeScriptSources(t *testing.T) {
	root := t.TempDir()
	for name, src := range map[string]string{"service.ts": "export const marker = 1;\n", "service.js": "export const marker = 2;\n", "main.ts": "import { marker } from './service.js';\n", "view.tsx": "export const View = () => null;\n", "view.jsx": "export const View = () => null;\n", "app.tsx": "import { View } from './view.jsx';\n", "types.d.ts": "export declare const value: number;\n", "typed.ts": "import { value } from './types.js';\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := openStore(t)
	if _, err := Index(s, root, nil); err != nil {
		t.Fatal(err)
	}
	for target, want := range map[string]string{"service.ts": "main.ts", "view.tsx": "app.tsx", "types.d.ts": "typed.ts"} {
		hits, err := query.New(s).BlastRadius(target)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, h := range hits {
			if h.File == want {
				found = true
			}
		}
		if !found {
			t.Errorf("%s missing %s in %+v", target, want, hits)
		}
	}
}
