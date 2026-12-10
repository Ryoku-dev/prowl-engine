package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerFindAdditionalLanguageValues(t *testing.T) {
	for _, tc := range []struct{ lang, file, source, name, kind string }{
		{"java", "A.java", "class A { static final int GLOBAL_LIMIT=73; }", "GLOBAL_LIMIT", "variable"},
		{"java record component", "A.java", "record A(int GLOBAL_LIMIT) {}", "GLOBAL_LIMIT", "variable"},
		{"java record varargs", "A.java", "record A(int... GLOBAL_LIMIT) {}", "GLOBAL_LIMIT", "variable"},
		{"kotlin", "a.kt", "const val GLOBAL_LIMIT=73", "GLOBAL_LIMIT", "variable"},
		{"php", "a.php", "<?php const GLOBAL_LIMIT=73;", "GLOBAL_LIMIT", "variable"},
		{"ruby", "a.rb", "GLOBAL_LIMIT=73", "GLOBAL_LIMIT", "variable"},
		{"ruby attribute reader", "a.rb", "class A\n  attr_reader :brightness\nend\n", "brightness", "method"},
		{"csharp", "a.cs", "class A { const int GLOBAL_LIMIT=73; }", "GLOBAL_LIMIT", "variable"},
		{"c", "a.c", "int GLOBAL_LIMIT;", "GLOBAL_LIMIT", "variable"},
		{"cpp", "a.cpp", "int *GLOBAL_LIMIT;", "GLOBAL_LIMIT", "variable"},
		{"swift", "a.swift", "let GLOBAL_LIMIT = 73", "GLOBAL_LIMIT", "variable"},
		{"dart", "a.dart", "const GLOBAL_LIMIT = 73;", "GLOBAL_LIMIT", "variable"},
		{"swift tuple", "a.swift", "let (GLOBAL_LIMIT, other) = (73, 2)", "GLOBAL_LIMIT", "variable"},
		{"dart field", "a.dart", "class C { int GLOBAL_LIMIT = 73; }", "GLOBAL_LIMIT", "property"},
		{"python stub", "a.pyi", "GLOBAL_LIMIT: int\n", "GLOBAL_LIMIT", "variable"},
		{"python class field", "a.py", "class Settings:\n    GLOBAL_LIMIT = 73\n", "GLOBAL_LIMIT", "variable"},
		{"cpp template", "a.tpp", "int GLOBAL_LIMIT = 73;", "GLOBAL_LIMIT", "variable"},
		{"extensionless node", "node-script", "#!/usr/bin/env node\nconst GLOBAL_LIMIT = 73;\n", "GLOBAL_LIMIT", "variable"},
		{"extensionless ruby", "ruby-script", "#!/usr/bin/env ruby\nGLOBAL_LIMIT = 73\n", "GLOBAL_LIMIT", "variable"},
		{"extensionless php", "php-script", "#!/usr/bin/php\n<?php const GLOBAL_LIMIT = 73;\n", "GLOBAL_LIMIT", "variable"},
		{"typescript declaration", "types.d.ts", "export declare const GLOBAL_LIMIT: number;\n", "GLOBAL_LIMIT", "variable"},
		{"typescript declared function", "types.d.ts", "export declare function configureLimit(): void;\n", "configureLimit", "function"},
		{"typescript declared method", "types.d.ts", "export declare class Client { configureLimit(): void; }\n", "configureLimit", "method"},
		{"typescript interface property", "types.d.ts", "export interface Options { GLOBAL_LIMIT: number; }\n", "GLOBAL_LIMIT", "property"},
		{"typescript namespace constant", "types.d.ts", "declare namespace API { const GLOBAL_LIMIT: number; }\n", "GLOBAL_LIMIT", "variable"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(root, tc.file), []byte(tc.source), 0600); err != nil {
				t.Fatal(err)
			}
			w := newWorker()
			defer w.close()
			result, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: tc.name})
			if err != nil {
				t.Fatal(err)
			}
			var hits []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
				File string `json:"file"`
			}
			if err := json.Unmarshal(result.Result, &hits); err != nil {
				t.Fatal(err)
			}
			for _, hit := range hits {
				if hit.Name == tc.name && hit.Kind == tc.kind && hit.File == tc.file {
					return
				}
			}
			t.Fatalf("missing symbol: %s", result.Result)
		})
	}
}
