package store

import (
	"fmt"
	"go/build/constraint"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestReceiverOwnerLargeConstraints(t *testing.T) {
	remaining := time.Second
	var tags []string
	for i := 0; i < 64; i++ {
		tags = append(tags, fmt.Sprintf("tag%d", i))
	}
	expr := strings.Join(tags, " && ")
	if got := receiverOwner(expr, []goOwner{{id: 1, expr: "tag30"}}, &remaining); got != 1 {
		t.Fatalf("owner=%d, want 1 for 64-tag implication", got)
	}
	if got := receiverOwner(expr, []goOwner{{id: 1, expr: "tag30"}, {id: 2, expr: "!tag30"}}, &remaining); got != 1 {
		t.Fatalf("owner=%d, want 1 for disjoint competing owner", got)
	}
	if got := receiverOwner(expr, []goOwner{{id: 1, expr: "tag30"}, {id: 2, expr: "tag31"}}, &remaining); got != 0 {
		t.Fatalf("owner=%d, want no owner for overlap", got)
	}
}

func TestReceiverOwnerMatchesExhaustiveTruthTable(t *testing.T) {
	remaining := time.Second
	rng := rand.New(rand.NewSource(42))
	var expression func(int) string
	expression = func(depth int) string {
		if depth == 0 {
			return []string{"a", "b", "c", "d"}[rng.Intn(4)]
		}
		switch rng.Intn(4) {
		case 0:
			return "!(" + expression(depth-1) + ")"
		case 1:
			return "(" + expression(depth-1) + " && " + expression(depth-1) + ")"
		case 2:
			return "(" + expression(depth-1) + " || " + expression(depth-1) + ")"
		default:
			return expression(0)
		}
	}
	for i := 0; i < 300; i++ {
		m := expression(3)
		owners := []goOwner{{id: 1, expr: expression(3)}, {id: 2, expr: expression(3)}}
		parse := func(s string) constraint.Expr {
			x, err := constraint.Parse("//go:build " + s)
			if err != nil {
				t.Fatal(err)
			}
			return x
		}
		method := parse(m)
		first := parse(owners[0].expr)
		second := parse(owners[1].expr)
		var want int64
		active, invalid := false, false
		for mask := 0; mask < 16; mask++ {
			eval := func(x constraint.Expr) bool {
				return x.Eval(func(tag string) bool { return mask&(1<<uint(tag[0]-'a')) != 0 })
			}
			if !eval(method) {
				continue
			}
			active = true
			var id int64
			if eval(first) {
				id = 1
			}
			if eval(second) {
				if id != 0 {
					invalid = true
					break
				}
				id = 2
			}
			if id == 0 || (want != 0 && want != id) {
				invalid = true
				break
			}
			want = id
		}
		if !active || invalid {
			want = 0
		}
		if got := receiverOwner(m, owners, &remaining); got != want {
			t.Fatalf("case %d method %q owners %#v got %d want %d", i, m, owners, got, want)
		}
	}
}

func TestReceiverOwnerGoTagAliases(t *testing.T) {
	remaining := time.Second
	if got := receiverOwner("boringcrypto", []goOwner{{id: 1, expr: "goexperiment.boringcrypto"}}, &remaining); got != 1 {
		t.Fatalf("alias owner=%d", got)
	}
	if got := receiverOwner("android", []goOwner{{id: 1, expr: "linux"}}, &remaining); got != 0 {
		t.Fatalf("custom android tag must not imply linux: %d", got)
	}
}

func TestReceiverOwnerExhaustedTimeIsUnknown(t *testing.T) {
	remaining := time.Duration(0)
	if got := receiverOwner("a", []goOwner{{id: 1, expr: "a"}}, &remaining); got != 0 {
		t.Fatalf("exhausted proof linked receiver %d", got)
	}
}

func TestReceiverOwnerUnconditionalDoesNotExhaustSolverBudget(t *testing.T) {
	remaining := time.Duration(0)
	if got := receiverOwner("", []goOwner{{id: 1, expr: ""}}, &remaining); got != 1 {
		t.Fatalf("unconditional owner=%d, want 1 with no solver time", got)
	}
}

func TestReceiverOwnerCgoBuildTagDoesNotGuaranteeCgoEnabled(t *testing.T) {
	remaining := time.Second
	if got := receiverOwner("cgo", []goOwner{{id: 1, expr: ";cgo"}}, &remaining); got != 0 {
		t.Fatalf("custom cgo tag incorrectly implies cgo enabled: %d", got)
	}
	if got := receiverOwner(";cgo", []goOwner{{id: 1, expr: "cgo"}}, &remaining); got != 1 {
		t.Fatalf("enabled cgo should imply cgo build tag, got %d", got)
	}
}

func BenchmarkReceiverOwnerUnconditional(b *testing.B) {
	remaining := time.Duration(0)
	owners := []goOwner{{id: 1}}
	for b.Loop() {
		if receiverOwner("", owners, &remaining) != 1 {
			b.Fatal("unlinked")
		}
	}
}
