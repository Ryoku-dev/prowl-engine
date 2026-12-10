package knowledge

import "testing"

func TestPinnedDecisionLockPlatformCoverage(t *testing.T) {
	for _, name := range []string{"linux", "darwin", "freebsd", "openbsd", "netbsd", "dragonfly"} {
		if !supportsPinnedDecisionLock(name) {
			t.Errorf("%s unexpectedly falls back", name)
		}
	}
	for _, name := range []string{"windows", "aix", "solaris", "unknown"} {
		if supportsPinnedDecisionLock(name) {
			t.Errorf("%s must preserve legacy host lock", name)
		}
	}
}
