package modelcache

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DiskOptions explicitly authorizes one owner/worktree/session domain. Key must
// be a caller-managed 32-byte encryption key, never saved by this package. Use a
// dedicated private directory. A mutable policy is checked before every access.
// Token IDs and plaintext prompts should not be persisted, even in this tier.
type DiskOptions struct {
	Directory, Scope string
	Key              []byte
	Allowed          func(context.Context) bool
	MaxEntries       int
	MaxBytes         int64
	TTL              time.Duration
}

type Disk struct {
	mu      sync.Mutex
	root    *os.Root
	aead    cipher.AEAD
	options DiskOptions
	now     func() time.Time
}

func OpenDisk(ctx context.Context, options DiskOptions) (*Disk, error) {
	if options.Directory == "" || options.Scope == "" || len(options.Key) != 32 || options.Allowed == nil {
		return nil, ErrDiskPolicy
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !options.Allowed(ctx) {
		return nil, ErrDiskPolicy
	}
	if options.MaxEntries <= 0 || options.MaxBytes <= 0 || options.TTL <= 0 {
		return nil, fmt.Errorf("modelcache: positive disk limits and TTL required")
	}
	if err := os.MkdirAll(options.Directory, 0700); err != nil {
		return nil, err
	}
	if err := privateDirectory(options.Directory); err != nil {
		return nil, err
	}
	scope := sha256.Sum256([]byte(options.Scope))
	dir := filepath.Join(options.Directory, hex.EncodeToString(scope[:]))
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	derive := hmac.New(sha256.New, options.Key)
	derive.Write([]byte("prowl-modelcache-disk-v1\x00" + options.Scope))
	block, err := aes.NewCipher(derive.Sum(nil))
	if err != nil {
		root.Close()
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		root.Close()
		return nil, err
	}
	options.Key = nil // cipher owns key material; don't retain caller's mutable slice
	return &Disk{root: root, aead: aead, options: options, now: time.Now}, nil
}

func privateDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("modelcache: disk directory must be private and not a symlink")
	}
	if err := privateOwner(info); err != nil {
		return err
	}
	return nil
}

func diskName(key Key) string { return hex.EncodeToString(key[:]) + ".cache" }

func (d *Disk) read(ctx context.Context, key Key) ([]byte, time.Time, bool) {
	if ctx.Err() != nil || !d.options.Allowed(ctx) {
		return nil, time.Time{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root == nil {
		return nil, time.Time{}, false
	}
	f, err := d.root.OpenFile(diskName(key), cacheReadFlags, 0)
	if err != nil {
		return nil, time.Time{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > d.options.MaxBytes || info.Size() < int64(d.aead.NonceSize()+d.aead.Overhead()+8) {
		return nil, time.Time{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil || int64(len(raw)) != info.Size() {
		return nil, time.Time{}, false
	}
	nonce := raw[:d.aead.NonceSize()]
	plain, err := d.aead.Open(nil, nonce, raw[d.aead.NonceSize():], key[:])
	if err != nil || len(plain) < 8 {
		return nil, time.Time{}, false
	}
	expires := time.Unix(0, int64(binary.LittleEndian.Uint64(plain[:8])))
	if ctx.Err() != nil || !d.options.Allowed(ctx) || !d.now().Before(expires) {
		return nil, time.Time{}, false
	}
	return plain[8:], expires, true
}

func (d *Disk) write(ctx context.Context, key Key, value []byte) {
	if ctx.Err() != nil || !d.options.Allowed(ctx) {
		return
	}
	size := int64(len(value) + 8 + d.aead.NonceSize() + d.aead.Overhead())
	if size > d.options.MaxBytes {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root == nil || ctx.Err() != nil || !d.options.Allowed(ctx) {
		return
	}
	unlock, err := privateLock(d.root)
	if err != nil {
		return
	}
	defer unlock()
	if !d.prune(size, diskName(key)) {
		return
	}
	nonce := make([]byte, d.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return
	}
	plain := make([]byte, 8+len(value))
	binary.LittleEndian.PutUint64(plain, uint64(d.now().Add(d.options.TTL).UnixNano()))
	copy(plain[8:], value)
	raw := d.aead.Seal(nonce, nonce, plain, key[:])
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return
	}
	name := hex.EncodeToString(random[:]) + ".tmp"
	f, err := d.root.OpenFile(name, cacheWriteFlags, 0600)
	if err != nil {
		return
	}
	defer d.root.Remove(name)
	_, err = f.Write(raw)
	closeErr := f.Close()
	if err != nil || closeErr != nil || ctx.Err() != nil || !d.options.Allowed(ctx) {
		return
	}
	_ = d.root.Rename(name, diskName(key))
}

// prune retains only this package's encrypted records, oldest first on eviction.
// Admission fails closed if the dedicated directory exceeds the bounded scan.
func (d *Disk) prune(incoming int64, replacement string) bool {
	f, err := d.root.Open(".")
	if err != nil {
		return false
	}
	defer f.Close()
	entries, err := f.ReadDir(d.options.MaxEntries + 10)
	if err != nil && err != io.EOF {
		return false
	}
	if len(entries) > d.options.MaxEntries+9 {
		return false
	}
	type record struct {
		name     string
		size     int64
		modified time.Time
	}
	var records []record
	var total int64
	for _, e := range entries {
		if e.Name() == ".lock" {
			continue
		}
		if strings.HasSuffix(e.Name(), ".tmp") {
			if d.root.Remove(e.Name()) != nil {
				return false
			}
			continue
		}
		if !strings.HasSuffix(e.Name(), ".cache") {
			return false
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		if e.Name() == replacement || !d.now().Before(info.ModTime().Add(d.options.TTL)) {
			if d.root.Remove(e.Name()) != nil {
				return false
			}
			continue
		}
		records = append(records, record{e.Name(), info.Size(), info.ModTime()})
		total += info.Size()
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].modified.Equal(records[j].modified) {
			return records[i].name < records[j].name
		}
		return records[i].modified.Before(records[j].modified)
	})
	for _, r := range records {
		if len(records) < d.options.MaxEntries && total+incoming <= d.options.MaxBytes {
			break
		}
		if d.root.Remove(r.name) != nil {
			return false
		}
		total -= r.size
		records = records[1:]
	}
	return total+incoming <= d.options.MaxBytes && len(records) < d.options.MaxEntries
}

// Clear removes this scope's cache records, never sibling scopes.
func (d *Disk) Clear() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root == nil {
		return os.ErrClosed
	}
	unlock, err := privateLock(d.root)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := d.root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(64)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".cache") || strings.HasSuffix(e.Name(), ".tmp") {
				if e := d.root.Remove(e.Name()); e != nil {
					return e
				}
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (d *Disk) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root == nil {
		return nil
	}
	err := d.root.Close()
	d.root = nil
	return err
}

// Permits applies the tier's current privacy policy to in-memory companion tiers.
func (d *Disk) Permits(ctx context.Context) bool {
	return ctx.Err() == nil && d.options.Allowed(ctx)
}
