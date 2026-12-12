package application

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/neur0map/prowl/internal/workspace"
)

// Only an owner admitted by research.Begin may access this private key. Source
// objects never enter this directory, so policy revocation cannot strand blobs.
func remoteContinuationKey(scope string) ([]byte, error) {
	home, err := workspace.BrainHome()
	if err != nil {
		return nil, errRemoteKey
	}
	hash := sha256.Sum256([]byte(scope))
	directory := filepath.Join(home, "cache", "remote-cursors", hex.EncodeToString(hash[:]))
	root, err := remotePrivateRoot(directory)
	if err != nil {
		return nil, errRemoteKey
	}
	defer root.Close()
	readKey := func() ([]byte, error) {
		st, err := root.Lstat("key")
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() != 32 {
			return nil, errRemoteKey
		}
		file, err := root.Open("key")
		if err != nil {
			return nil, err
		}
		defer file.Close()
		actual, err := file.Stat()
		if err != nil || !os.SameFile(st, actual) {
			return nil, errRemoteKey
		}
		data, err := io.ReadAll(io.LimitReader(file, 33))
		if err != nil || len(data) != 32 {
			return nil, errRemoteKey
		}
		return data, nil
	}
	if key, err := readKey(); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errRemoteKey
	}
	var key [32]byte
	var suffix [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, errRemoteKey
	}
	if _, err := rand.Read(suffix[:]); err != nil {
		return nil, errRemoteKey
	}
	name := "key-" + hex.EncodeToString(suffix[:])
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, errRemoteKey
	}
	defer root.Remove(name)
	_, err = file.Write(key[:])
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return nil, errRemoteKey
	}
	// Link publishes complete bytes without overwriting a competing creator.
	if err := root.Link(name, "key"); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errRemoteKey
	}
	return readKey()
}

func remotePrivateRoot(directory string) (*os.Root, error) {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	volume := filepath.VolumeName(absolute)
	root, err := os.OpenRoot(volume + string(os.PathSeparator))
	if err != nil {
		return nil, err
	}
	components := strings.Split(strings.TrimPrefix(absolute, volume+string(os.PathSeparator)), string(os.PathSeparator))
	for i, name := range components {
		if name == "" {
			continue
		}
		st, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			err = root.Mkdir(name, 0700)
			if err != nil && !errors.Is(err, os.ErrExist) {
				root.Close()
				return nil, err
			}
			st, err = root.Lstat(name)
		}
		if err != nil {
			root.Close()
			return nil, err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || (i == len(components)-1 && st.Mode().Perm()&0077 != 0) {
			root.Close()
			return nil, errRemoteKey
		}
		next, err := root.OpenRoot(name)
		if err != nil {
			root.Close()
			return nil, err
		}
		actual, err := next.Stat(".")
		root.Close()
		if err != nil || !os.SameFile(st, actual) {
			next.Close()
			return nil, errRemoteKey
		}
		root = next
	}
	return root, nil
}
