package extract

import "testing"

func TestNameAndParentOffsetsUseOneBasedBytesAndZeroMeansUnknown(t *testing.T) {
	result := mustExtract(t, "python", "class A:\n    def method(self): pass\n")
	var class, method Symbol
	for _, symbol := range result.Symbols {
		switch symbol.Name {
		case "A":
			class = symbol
		case "method":
			method = symbol
		}
	}
	if class.NameOffset != 7 || class.ParentOffset != 0 || method.ParentOffset != 7 {
		t.Fatalf("unexpected offsets: class=%+v method=%+v", class, method)
	}
}
