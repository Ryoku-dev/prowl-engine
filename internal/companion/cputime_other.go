//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package companion

import "time"

// processCPU is unavailable here; evaluations report wall time only.
func processCPU() (time.Duration, bool) { return 0, false }
