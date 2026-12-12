//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package modelcache

import (
	"fmt"
	"os"
)

const cacheReadFlags = os.O_RDONLY
const cacheWriteFlags = os.O_WRONLY | os.O_CREATE | os.O_EXCL

// Unix ownership and no-follow protections cannot be established here. Refuse
// the optional disk tier rather than silently weakening its privacy contract.
func privateOwner(os.FileInfo) error {
	return fmt.Errorf("modelcache: private disk tier requires Unix ownership/no-follow support")
}

func privateLock(*os.Root) (func(), error) {
	return nil, fmt.Errorf("modelcache: private disk scope locking unavailable")
}
