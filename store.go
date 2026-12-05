package disposable

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// errNotAFile reports a storage path that holds no regular file, which PHP treats as absent
// through its is_file check.
var errNotAFile = errors.New("not a regular file")

// SaveToStorage writes domains to the storage file as a JSON array, makes them the list in this
// process, and puts the same list in the cache: PHP's saveToStorage followed by bootstrap and
// saveToCache.
//
// An empty list, an empty entry or a list over MaxListBytes is refused and nothing changes.
// When the file is written but the cache cannot be updated, the error wraps ErrCacheWrite.
func (d *Domains) SaveToStorage(ctx context.Context, domains []string) error {
	data, err := encodeList(domains)
	if err != nil {
		return err
	}
	return d.commit(ctx, slices.Clone(domains), data)
}

// commit is the one write path. It stores the list, installs it here, then publishes it to the
// cache, all under the lock the loads take, so no load can interleave.
func (d *Domains) commit(ctx context.Context, entries []string, data []byte) error {
	if d.storagePath == "" {
		return ErrNoStorage
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := writeStorage(d.storagePath, data); err != nil {
		return fmt.Errorf("disposable: writing the storage file %s: %w", d.storagePath, err)
	}
	s := newSnapshot(entries, d.blocked)
	s.digest = sha256.Sum256(data)
	d.current.Store(s)
	d.loaded.Store(d.clock().UnixNano())
	d.stale.Store(false)
	d.note(nil)
	if d.cache != nil {
		if err := d.cache.Put(ctx, d.cacheKey, data, d.cacheTTL); err != nil {
			return fmt.Errorf("%w: the list is saved in %s: %w", ErrCacheWrite, d.storagePath, err)
		}
	}
	return nil
}

// FlushStorage removes the storage file, PHP's flushStorage. A missing file is not an error, and
// neither is a path that is not a regular file. The next check reloads the list; PHP waited for
// bootstrap.
func (d *Domains) FlushStorage() error {
	if d.storagePath == "" {
		return nil
	}
	info, err := os.Stat(d.storagePath)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	if err := os.Remove(d.storagePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("disposable: removing the storage file %s: %w", d.storagePath, err)
	}
	d.stale.Store(true)
	return nil
}

// readStorage reads the storage file, if there is a regular file at path.
func readStorage(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is a %s", errNotAFile, path, info.Mode().Type())
	}
	if info.Size() > MaxListBytes {
		return nil, fmt.Errorf("%w: %s holds %d bytes, the limit is %d", ErrTooLarge, path, info.Size(), MaxListBytes)
	}
	return io.ReadAll(io.LimitReader(file, MaxListBytes+1))
}

// writeStorage writes data to path so a reader sees either the old file or the new one, never
// a partial list: a temporary file in the same directory, flushed, then renamed over the target.
// A failed write leaves the old file as it was.
func writeStorage(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	// Best effort: the rename itself is durable on most file systems.
	if handle, err := os.Open(dir); err == nil {
		handle.Sync()
		handle.Close()
	}
	return nil
}

// SaveToCache puts domains in the cache for CacheTTL, PHP's saveToCache. Without a cache it does
// nothing. An empty list or an empty entry is an error, where PHP stored the empty list.
func (d *Domains) SaveToCache(ctx context.Context, domains []string) error {
	if d.cache == nil {
		return nil
	}
	data, err := encodeList(domains)
	if err != nil {
		return err
	}
	return d.cache.Put(ctx, d.cacheKey, data, d.cacheTTL)
}

// FlushCache removes the cached list, PHP's flushCache. Without a cache it does nothing.
func (d *Domains) FlushCache(ctx context.Context) error {
	if d.cache == nil {
		return nil
	}
	return d.cache.Forget(ctx, d.cacheKey)
}

// Cache keeps the list between processes: the three operations PHP's DisposableDomains uses on
// Laravel's cache repository. The value is the stored JSON array.
type Cache interface {
	// Get returns the cached value, or ok false when the key is missing. An error wrapping
	// ErrInvalidList reports a value that is not JSON; any other error is the store failing.
	Get(ctx context.Context, key string) (value []byte, ok bool, err error)
	// Put stores value under key for ttl.
	Put(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// Forget removes key.
	Forget(ctx context.Context, key string) error
}
