package query

import "testing"

func TestRustConditionalDirectCalls(t *testing.T) {
	source := `fn run() {
    target();
    #[cfg(feature = "extra")]
    { target(); }
    #[cfg(not(feature = "extra"))]
    { target(); }
    #[cfg(target_os = "linux")]
    { target(); }
}
`
	positions, ok := syntaxCallPositions("src/lib.rs", source, "target", false)
	if !ok {
		t.Fatal("could not parse Rust source")
	}
	for _, tc := range []struct {
		name     string
		features []string
		known    bool
		cfg      map[string]bool
		want     []int
		limited  bool
	}{
		{"empty", nil, true, map[string]bool{"target_os=\"linux\"": true}, []int{1, 5, 7}, false},
		{"extra", []string{"extra"}, true, map[string]bool{}, []int{1, 3}, false},
		{"unknown", nil, false, nil, []int{1}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, limited, ok := rustFilterConditionalCalls(source, positions, tc.features, tc.known, tc.cfg)
			if !ok || limited != tc.limited || len(got) != len(tc.want) {
				t.Fatalf("got %v limited=%v ok=%v", got, limited, ok)
			}
			for _, row := range tc.want {
				if len(got[row]) != 1 {
					t.Fatalf("missing row %d: %v", row, got)
				}
			}
		})
	}
}
