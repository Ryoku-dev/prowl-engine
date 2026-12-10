package query

import (
	"github.com/neur0map/prowl/internal/store"
	"testing"
)

func TestSpanRejectsPastEOFAndExpandsQMLPlaceholder(t *testing.T) {
	dir := t.TempDir()
	writeSpanFile(t, dir, "Main.qml", "Item {\r\n    width: 2\r\n}\r\n")
	q := indexedAt(t, dir)
	body, start, end, ok := q.readSpan(dir, store.SymbolHit{File: "Main.qml", Kind: "component", Line: 1, EndLine: 1})
	if !ok || start != 1 || end < 3 || string(body) != "Item {\n    width: 2\n}\n" {
		t.Fatalf("component span=%q %d-%d ok=%v", body, start, end, ok)
	}
	_, _, _, ok = q.readSpan(dir, store.SymbolHit{File: "Main.qml", Kind: "variable", Line: 20, EndLine: 21})
	if ok {
		t.Fatal("accepted a range past EOF")
	}
}
