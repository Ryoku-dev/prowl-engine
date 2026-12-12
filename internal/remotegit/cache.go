package remotegit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/neur0map/prowl/internal/netpolicy"
	"github.com/neur0map/prowl/internal/remotegit/object"
	"github.com/neur0map/prowl/internal/remotegit/pack"
)

var ErrCache = errors.New("unsafe or corrupt remote git cache")

// Atomic replacements and hash validation protect readers; a private advisory
// lock serializes quota admission across clients and processes.

type objectCache struct {
	dir    string
	max    int64
	mu     sync.Mutex
	root   *os.Root
	closed bool
}

// privateRoot creates each missing component relative to an open parent and
// refuses symlinks. The final directory must not be accessible to other users.
func privateRoot(path string) (*os.Root, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if filepath.Dir(abs) == abs {
		return nil, ErrCache
	}
	volume := filepath.VolumeName(abs)
	root, err := os.OpenRoot(volume + string(os.PathSeparator))
	if err != nil {
		return nil, err
	}
	components := strings.Split(strings.TrimPrefix(abs, volume+string(os.PathSeparator)), string(os.PathSeparator))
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
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, ErrCache
		}
		if i == len(components)-1 && st.Mode().Perm()&0077 != 0 {
			root.Close()
			return nil, fmt.Errorf("%w: directory permissions must be 0700", ErrCache)
		}
		child, err := root.OpenRoot(name)
		if err != nil {
			root.Close()
			return nil, err
		}
		actual, err := child.Stat(".")
		root.Close()
		if err != nil || !os.SameFile(st, actual) {
			child.Close()
			return nil, ErrCache
		}
		root = child
	}
	return root, nil
}
func (c *objectCache) init() error {
	if c.closed {
		return ErrClosed
	}
	if c.root != nil {
		return nil
	}
	root, err := privateRoot(c.dir)
	if err != nil {
		return err
	}
	c.root = root
	return nil
}
func (c *objectCache) get(oid object.OID, max int64) (object.Type, []byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.init(); err != nil {
		return 0, nil, false, err
	}
	st, err := c.root.Lstat(oid.String())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() < 1 {
		return 0, nil, false, ErrCache
	}
	if st.Size()-1 > max {
		return 0, nil, false, &LimitError{Resource: "object-bytes"}
	}
	f, err := openCacheObject(c.root, oid.String())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return 0, nil, false, err
	}
	if !os.SameFile(st, actual) {
		return 0, nil, false, nil
	} // concurrently replaced: a miss, never authorization
	raw, err := netpolicy.ReadBody(f, max+1)
	if err != nil {
		return 0, nil, false, err
	}
	if len(raw) < 1 {
		return 0, nil, false, ErrCache
	}
	typ := object.Type(raw[0])
	if typ < object.Commit || typ > object.Tag || object.Hash(typ, raw[1:]) != oid {
		return 0, nil, false, ErrCache
	}
	return typ, raw[1:], true, nil
}

type cacheFile struct {
	name string
	size int64
	time int64
}

func (c *objectCache) putBatch(ctx context.Context, raws []pack.Raw) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.init(); err != nil {
		return err
	}
	// Include every regular entry in the quota, including interrupted temporary
	unlock, err := lockCacheFile(ctx, c.root)
	if err != nil {
		return err
	}
	defer unlock()
	// files; never follow an entry while calculating or reclaiming storage.
	dir, err := c.root.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(20001)
	dir.Close()
	if err != nil && err != io.EOF {
		return err
	}
	if len(entries) > 20000 {
		return fmt.Errorf("%w: entry count", ErrCache)
	}
	var total int64
	var files []cacheFile
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Name() == ".lock" {
			continue
		}
		validName := strings.HasPrefix(entry.Name(), "tmp-") && len(entry.Name()) == 36 && object.IsHex(strings.TrimPrefix(entry.Name(), "tmp-"))
		if _, e := object.ParseOID(entry.Name()); e == nil {
			validName = true
		}
		if !validName {
			return fmt.Errorf("%w: unexpected entry", ErrCache)
		}
		st, err := c.root.Lstat(entry.Name())
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return ErrCache
		}
		if st.Size() < 0 {
			return ErrCache
		}
		if st.Size() > c.max-total {
			if err := c.root.Remove(entry.Name()); err != nil {
				return err
			}
			continue
		}
		total += st.Size()
		files = append(files, cacheFile{entry.Name(), st.Size(), st.ModTime().UnixNano()})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].time == files[j].time {
			return files[i].name < files[j].name
		}
		return files[i].time < files[j].time
	})
	evict := func(need int64) error {
		for (total+need > c.max || len(files) >= 19999) && len(files) > 0 {
			f := files[0]
			files = files[1:]
			if err := c.root.Remove(f.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			total -= f.size
		}
		return nil
	}
	for _, raw := range raws {
		if err := ctx.Err(); err != nil {
			return err
		}
		if object.Hash(raw.Type, raw.Data) != raw.OID {
			return ErrCache
		}
		size := int64(len(raw.Data)) + 1
		if size > c.max {
			continue
		} // valid data is usable for this invocation, not persisted
		if st, err := c.root.Lstat(raw.OID.String()); err == nil {
			if !st.Mode().IsRegular() {
				return ErrCache
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := evict(size); err != nil {
			return err
		}
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return err
		}
		name := "tmp-" + hex.EncodeToString(nonce[:])
		f, err := c.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write([]byte{byte(raw.Type)})
		if err == nil {
			var n int
			n, err = f.Write(raw.Data)
			if err == nil && n != len(raw.Data) {
				err = io.ErrShortWrite
			}
		}
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err == nil {
			err = closeErr
		}
		if err != nil {
			_ = c.root.Remove(name)
			return err
		}
		if err = c.root.Rename(name, raw.OID.String()); err != nil {
			_ = c.root.Remove(name)
			return err
		}
		total += size
		files = append(files, cacheFile{raw.OID.String(), size, 0})
	}
	return nil
}
func (c *objectCache) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.root != nil {
		return c.root.Close()
	}
	return nil
}
