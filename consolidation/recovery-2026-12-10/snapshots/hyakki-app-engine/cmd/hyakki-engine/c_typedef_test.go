package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerFindCDeclaratorTypedefs(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	src := "typedef unsigned long *IndexPtr;\ntypedef char Buffer[64];\ntypedef int (*Callback)(int);\ntypedef char **Argv, *Text;\ntypedef int (*Handlers[3])(float);\ntypedef int &IndexRef;\ntypedef int &&MoveRef;\nstruct Widget {}; typedef void (Widget::*MemberHandler)(int);\n"
	if err := os.WriteFile(filepath.Join(root, "a.h"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	w := newWorker()
	defer w.close()
	for _, name := range []string{"IndexPtr", "Buffer", "Callback", "Argv", "Text", "Handlers", "IndexRef", "MoveRef", "MemberHandler"} {
		res, err := w.query(context.Background(), request{Root: root, State: state, Operation: "find", Query: name})
		if err != nil {
			t.Fatal(err)
		}
		var hits []struct{ Name, Kind string }
		if err := json.Unmarshal(res.Result, &hits); err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, h := range hits {
			if h.Name == name && h.Kind == "type" {
				count++
			}
		}
		if count != 1 {
			t.Errorf("want one %s typedef, got %d: %s", name, count, res.Result)
		}
	}
}
