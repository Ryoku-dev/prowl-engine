package query

import (
	"fmt"
	"reflect"
	"testing"
)

func TestRustReachableReexportsDeterministicAtLimit(t *testing.T) {
	edges := make(map[string]string, 4100)
	for i := 0; i < 4100; i++ {
		edges[fmt.Sprintf("alias%04d", i)] = "target"
	}
	var previous map[string]bool
	for run := 0; run < 3; run++ {
		got, limited, err := rustReachableReexports("target", edges, nil, rustModuleGraph{}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !limited || len(got) != 4096 {
			t.Fatalf("limited=%v paths=%d", limited, len(got))
		}
		if run > 0 && !reflect.DeepEqual(previous, got) {
			t.Fatal("capped paths changed between identical queries")
		}
		previous = got
	}
}
