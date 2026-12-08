package disposable_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// orderedCache is a spyCache whose first Put waits until it is released. Every later Put
// fails, as a store that refuses writes.
type orderedCache struct {
	spyCache
	calls   atomic.Int32
	entered chan struct{} // closed when the first Put has started
	release chan struct{} // closed to let the first Put return
}

func newOrderedCache() *orderedCache {
	return &orderedCache{entered: make(chan struct{}), release: make(chan struct{})}
}

func (c *orderedCache) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if c.calls.Add(1) == 1 {
		close(c.entered)
		<-c.release
		return c.spyCache.Put(ctx, key, value, ttl)
	}
	return errors.New("cache is read-only")
}

// enteredFirst waits until the first Put has started.
func (c *orderedCache) enteredFirst(t *testing.T) {
	t.Helper()
	select {
	case <-c.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing wrote the cache")
	}
}

// The scenario of the security review: a cache-only save writes the cache and makes this
// process trust it again; a storage save whose cache write fails makes it distrust the cache.
// The two take the lock of the write path one after the other. Without that, the cache-only
// write could finish after the newer failure, clear its distrust, and the next refresh would
// bring the older cached list back over the saved list.
func TestSaveToCacheIsSerialisedWithSaves(t *testing.T) {
	ctx := context.Background()
	cache := newOrderedCache()
	d := newList(t, []string{"old.example"}, disposable.WithCache(cache), disposable.WithRefreshInterval(time.Nanosecond))
	only := make(chan error, 1)
	go func() { only <- d.SaveToCache(ctx, []string{"third.example"}) }()
	cache.enteredFirst(t)
	saved := make(chan error, 1)
	go func() { saved <- d.SaveToStorage(ctx, []string{"new.example"}) }()
	time.Sleep(100 * time.Millisecond)
	if cache.calls.Load() != 1 {
		t.Fatal("a storage save reached the cache while a cache-only save was writing it")
	}
	close(cache.release)
	if err := <-only; err != nil {
		t.Fatalf("SaveToCache: %v", err)
	}
	if err := <-saved; !errors.Is(err, disposable.ErrCacheWrite) {
		t.Fatalf("SaveToStorage = %v, want ErrCacheWrite", err)
	}
	// The newer failure's distrust stands: the cache-only list is not read back.
	for range 3 {
		if !d.IsDisposable(ctx, "x@new.example") || d.IsDisposable(ctx, "x@third.example") {
			t.Fatal("the cached list came back over the saved list after a refresh")
		}
	}
}

// FlushStorage waits for a save in progress, so it cannot remove the file under a save that
// has written it and is still publishing it to the cache.
func TestFlushStorageWaitsForASave(t *testing.T) {
	ctx := context.Background()
	cache := newOrderedCache()
	d := newList(t, []string{"start.example"}, disposable.WithCache(cache))
	saved := make(chan error, 1)
	go func() { saved <- d.SaveToStorage(ctx, []string{"saved.example"}) }()
	cache.enteredFirst(t) // The file is written; the save is in its cache write.
	flushed := make(chan error, 1)
	go func() { flushed <- d.FlushStorage() }()
	select {
	case err := <-flushed:
		t.Fatalf("FlushStorage returned (%v) while a save was in progress", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(cache.release)
	if err := <-saved; err != nil {
		t.Fatalf("SaveToStorage: %v", err)
	}
	if err := <-flushed; err != nil {
		t.Fatalf("FlushStorage: %v", err)
	}
	if _, err := os.Stat(d.StoragePath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the storage file still exists after the flush: %v", err)
	}
}

func TestFlushStorageAfterExternalRemoval(t *testing.T) {
	d := newStored(t, []string{"stored.example"})
	ctx := context.Background()
	if !d.IsDisposable(ctx, "x@stored.example") {
		t.Fatal("the stored list is not in use")
	}
	if err := os.Remove(d.StoragePath()); err != nil {
		t.Fatal(err)
	}
	if !d.IsDisposable(ctx, "x@stored.example") {
		t.Fatal("precondition: a list without a refresh interval is loaded once and is still in use")
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatalf("FlushStorage on a missing file: %v", err)
	}
	if d.IsDisposable(ctx, "x@stored.example") || !d.IsDisposable(ctx, "x@yopmail.com") {
		t.Fatal("the removed list is still in use after FlushStorage")
	}
}

// ReloadFromStorage skips the cache and loads the file under the lock of the write path, so a
// cache-only save in flight ends before the skip is set and cannot bring its list back.
func TestReloadFromStorageAfterAWriteInFlight(t *testing.T) {
	ctx := context.Background()
	cache := newOrderedCache()
	d := newList(t, []string{"disk.example"}, disposable.WithCache(cache), disposable.WithRefreshInterval(time.Nanosecond))
	saved := make(chan error, 1)
	go func() { saved <- d.SaveToCache(ctx, []string{"cache.example"}) }()
	cache.enteredFirst(t) // The save is inside its cache write, holding the lock.
	reloaded := make(chan error, 1)
	go func() { reloaded <- d.ReloadFromStorage(ctx) }()
	time.Sleep(50 * time.Millisecond) // The reload waits for the lock; it cannot finish earlier.
	select {
	case err := <-reloaded:
		t.Fatalf("ReloadFromStorage returned (%v) while a save was in progress", err)
	default:
	}
	close(cache.release)
	if err := <-saved; err != nil {
		t.Fatalf("SaveToCache: %v", err)
	}
	if err := <-reloaded; err != nil {
		t.Fatalf("ReloadFromStorage: %v", err)
	}
	for range 3 {
		if !d.IsDisposable(ctx, "x@disk.example") || d.IsDisposable(ctx, "x@cache.example") {
			t.Fatal("the cached list is in use after ReloadFromStorage, not the file's")
		}
	}
}
