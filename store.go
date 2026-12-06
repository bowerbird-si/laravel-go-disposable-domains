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

// errAbsent reports a storage path that holds a directory, which reads as no storage file, as
// PHP's is_file check does.
var errAbsent = errors.New("no storage file")

// errNotAFile reports a storage path that holds something other than a regular file or a
// directory, such as a FIFO or a device: unexpected, and reported.
var errNotAFile = errors.New("not a regular file")

// SaveToStorage writes domains to the storage file as a JSON array, makes them the list in this
// process, and puts the same list in the cache: PHP's saveToStorage followed by bootstrap and
// saveToCache.
//
// An empty list, an empty entry or a list over MaxListBytes is refused and nothing changes. A
// missing parent directory is created. When the file is written but the cache cannot be
// updated, the error wraps ErrCacheWrite: the list stays in use here, and this process reads
// the storage file instead of the cache until an update reaches the cache again.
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
			// The cache still holds the previous list, or nothing usable: a load
			// must not bring it back over the list just saved.
			d.cacheDistrusted.Store(true)
			return fmt.Errorf("%w: the list is saved in %s: %w", ErrCacheWrite, d.storagePath, err)
		}
		d.cacheDistrusted.Store(false)
	}
	return nil
}

// FlushStorage removes the storage file, PHP's flushStorage. A missing file is not an error,
// and neither is a path that is no regular file. The next check reloads the list; PHP waited
// for bootstrap. It takes the lock of the write path, so it cannot interleave with a save and
// leave the saved list in use without its file.
func (d *Domains) FlushStorage() error {
	if d.storagePath == "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	info, err := os.Stat(d.storagePath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("disposable: checking the storage file %s: %w", d.storagePath, err)
	}
	if err == nil && info.Mode().IsRegular() {
		if err := os.Remove(d.storagePath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("disposable: removing the storage file %s: %w", d.storagePath, err)
		}
	}
	// The list in use may have come from a file that another process removed before this
	// call: a reload reconciles it with the storage either way.
	d.stale.Store(true)
	return nil
}

// readStorage reads the storage file, if there is a regular file at path. A directory gives
// errAbsent; another file type gives an error wrapping errNotAFile.
func readStorage(path string) ([]byte, error) {
	file, info, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info.Size() > MaxListBytes {
		return nil, fmt.Errorf("%w: %s holds %d bytes, the limit is %d", ErrTooLarge, path, info.Size(), MaxListBytes)
	}
	return io.ReadAll(io.LimitReader(file, MaxListBytes+1))
}

// writeStorage writes data to path so a reader sees either the old file or the new one, never
// a partial list: a temporary file in the same directory, flushed, then renamed over the target.
// A missing parent directory is created; a failed write leaves the old file as it was.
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
// nothing, as PHP did for an omitted, null or empty list. With a cache, an empty list or an
// empty entry is an error and the cached list stays as it was; PHP did nothing then.
//
// It takes the lock of the write path, so the write and the trust it restores cannot interleave
// with a save whose cache write failed. That trust is this process's own: a process that
// distrusted its cache reads it again after its own successful write, or after it is built
// again, not after another process updated the list.
func (d *Domains) SaveToCache(ctx context.Context, domains []string) error {
	if d.cache == nil {
		return nil
	}
	data, err := encodeList(domains)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.cache.Put(ctx, d.cacheKey, data, d.cacheTTL); err != nil {
		return fmt.Errorf("disposable: writing the cache: %w", err)
	}
	d.cacheDistrusted.Store(false)
	return nil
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
//
// The cache key is trusted: whoever can write it chooses the list, because a cached list is
// used before the storage file. Give write access to the cache store only to the application
// and to what runs its updates, and run one update at a time: the service of one process
// serialises its own writes, not those of another process.
type Cache interface {
	// Get returns the cached value, or ok false when the key is missing. An error wrapping
	// ErrInvalidList reports a value that is not JSON; any other error is the store failing.
	Get(ctx context.Context, key string) (value []byte, ok bool, err error)
	// Put stores value under key for ttl.
	Put(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// Forget removes key.
	Forget(ctx context.Context, key string) error
}
