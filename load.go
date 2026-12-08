package disposable

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"
)

// bundledDigest is the SHA-256 of data/domains.json, which BundledSHA256 records in hex.
var bundledDigest = sha256.Sum256([]byte(bundledJSON))

// list returns the snapshot in use. It loads the list on the first call, and reloads it when a
// write or FlushStorage happened or RefreshInterval has passed. One caller reloads at a time;
// the others keep the current list.
func (d *Domains) list(ctx context.Context) *snapshot {
	current := d.current.Load()
	if current != nil {
		if !d.due() {
			return current
		}
		if !d.mu.TryLock() {
			return current
		}
	} else {
		d.mu.Lock()
	}
	err, repeat := error(nil), false
	if d.due() { // Checked again under the lock: another caller may just have reloaded.
		err = d.load(ctx)
		// Decided under the lock, in the order of the loads: the handler runs outside it.
		repeat = err != nil && d.reported == err.Error()
		d.note(err)
	}
	d.mu.Unlock()
	if err != nil && !repeat {
		d.onError(ctx, err)
	}
	return d.current.Load()
}

// due reports whether the list must be loaded before the next check.
func (d *Domains) due() bool {
	if d.current.Load() == nil || d.stale.Load() {
		return true
	}
	if d.settings.refreshInterval <= 0 {
		return false
	}
	loaded := d.loaded.Load()
	return loaded == 0 || d.clock().Sub(time.Unix(0, loaded)) >= d.settings.refreshInterval
}

// load reads the list the way PHP's bootstrap does: the cache, then the storage file, then the
// bundled list. It always installs a list and returns the errors met on the way. The caller
// holds d.mu. It never writes the cache, and it skips a cache this process could not write to,
// so an older cached list never replaces the list just saved.
func (d *Domains) load(ctx context.Context) error {
	d.stale.Store(false)
	d.loaded.Store(d.clock().UnixNano())
	var errs []error
	if d.cache != nil && !d.cacheDistrusted.Load() {
		data, ok, err := d.cache.Get(ctx, d.cacheKey)
		entries, perr := []string(nil), error(nil)
		if err == nil {
			entries, perr = parseBounded(data)
		}
		switch {
		case err == nil && ok && perr == nil:
			d.install(entries, sha256.Sum256(data))
			return nil
		case err == nil && ok, errors.Is(err, ErrInvalidList):
			// Not a list, or not even JSON as the cache adapter reports it. PHP flushes such a
			// value silently and reads the storage file.
		case err != nil:
			// A cache that cannot be read is no reason to drop the list in use.
			if d.current.Load() != nil {
				return fmt.Errorf("disposable: the cache could not be read, the current list is kept: %w", err)
			}
			errs = append(errs, fmt.Errorf("disposable: the cache could not be read: %w", err))
		}
		if ok || errors.Is(err, ErrInvalidList) {
			// The removal is a call apart from the read: a valid list that another process publishes
			// in between is removed too, and loads then read the storage file, or the bundled list,
			// until a write fills the cache again.
			if ferr := d.cache.Forget(ctx, d.cacheKey); ferr != nil {
				errs = append(errs, fmt.Errorf("disposable: the invalid cached list could not be removed: %w", ferr))
			}
		}
	}
	if d.storagePath != "" {
		data, err := readStorage(d.storagePath)
		entries, perr := []string(nil), error(nil)
		if err == nil {
			entries, perr = parseBounded(data)
		}
		switch {
		case err == nil && perr == nil:
			d.install(entries, sha256.Sum256(data))
			return errors.Join(errs...)
		case err == nil:
			// PHP threw a TypeError for a file that is not an array, and accepted an empty one.
			errs = append(errs, fmt.Errorf("disposable: the storage file %s is not a valid list, the bundled list is used: %w", d.storagePath, perr))
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, errAbsent):
			// No storage file: the bundled list, as PHP's is_file check.
		default:
			errs = append(errs, fmt.Errorf("disposable: the storage file %s could not be read, the bundled list is used: %w", d.storagePath, err))
		}
	}
	d.installBundled()
	return errors.Join(errs...)
}

// install indexes the list in data unless those are the bytes already loaded.
func (d *Domains) install(entries []string, digest [32]byte) {
	if current := d.current.Load(); current != nil && current.digest == digest {
		return
	}
	s := newSnapshot(entries, d.blocked)
	s.digest = digest
	d.current.Store(s)
}

// installBundled installs the bundled list without this instance's whitelist.
func (d *Domains) installBundled() {
	if d.fromBundled == nil {
		d.fromBundled = newSnapshot(bundled(), d.blocked)
		d.fromBundled.digest = bundledDigest
	}
	d.current.Store(d.fromBundled)
}

// note records err as the last load error, or its absence. The caller holds d.mu.
func (d *Domains) note(err error) {
	if err == nil {
		d.reported = ""
		return
	}
	d.reported = err.Error()
}

// Bootstrap reloads the list now, PHP's bootstrap: the cache, then the storage file, then the
// bundled list. It returns the errors met on the way instead of passing them to the error
// handler; the list ends up loaded in any case, and when the cache cannot be read it keeps the
// current list.
func (d *Domains) Bootstrap(ctx context.Context) error {
	d.mu.Lock()
	err := d.load(ctx)
	d.note(err)
	d.mu.Unlock()
	return err
}

// ReloadFromStorage loads the list from the storage file again, or the bundled list when there
// is none, without reading the cache, and skips the cache until one of this process's writes
// reaches it again. It is what an update that finds it lost its lock after its save calls: its
// list may be in the cache, older than the file. The skip and the load happen under the lock of
// the write path, so a write in flight either ends before both or starts after them. The
// errors met on the way are returned as Bootstrap returns them.
func (d *Domains) ReloadFromStorage(ctx context.Context) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cacheDistrusted.Store(true)
	err := d.load(ctx)
	d.note(err)
	return err
}

// Domains returns a copy of the loaded entries as stored, in their stored order and without
// the whitelisted ones, PHP's getDomains. It loads the list first when needed.
func (d *Domains) Domains(ctx context.Context) []string {
	return slices.Clone(d.list(ctx).entries)
}
