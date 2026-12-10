package extract

import "testing"

func TestCppArithmeticPreprocessorConditions(t *testing.T) {
	r := mustExtract(t, "cpp", `#if 3 + 4 * 2 == 11
int live_arithmetic;
#else
int dead_arithmetic;
#endif
#if -1
int live_negative;
#else
int dead_negative;
#endif
#if (8 >> 2) == 2 && (6 & 3) == 2
int live_bits;
#else
int dead_bits;
#endif
#if 1 / 0 == 0
int unknown_division;
#else
int unknown_division_else;
#endif
#if (9223372036854775807 + 1) == 0
int unknown_overflow;
#else
int unknown_overflow_else;
#endif
`)
	for _, name := range []string{"live_arithmetic", "live_negative", "live_bits", "unknown_division", "unknown_division_else", "unknown_overflow", "unknown_overflow_else"} {
		if !has(symNames(r, "variable"), name) {
			t.Errorf("missing potentially active %s", name)
		}
	}
	for _, name := range []string{"dead_arithmetic", "dead_negative", "dead_bits"} {
		if has(symNames(r, "variable"), name) {
			t.Errorf("included inactive %s", name)
		}
	}
}
