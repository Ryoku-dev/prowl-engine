//go:build !unix && !windows

package workspace

import (
	"github.com/neur0map/prowl/internal/boundedio"
	"os"
)

func directoryIdentity(string) (string, error)                 { return "", boundedio.ErrUnsupported }
func mountRoot(string) bool                                    { return true }
func platformFileIdentity(string, os.FileInfo) (string, error) { return "", boundedio.ErrUnsupported }
