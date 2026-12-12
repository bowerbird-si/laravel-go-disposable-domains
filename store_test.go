package disposable_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// SaveToStorage writes a JSON array, makes it the list at once, and puts the same bytes in the
// cache: the end state of PHP's disposable:update.
func TestSaveToStorage(t *testing.T) {
	cache := &spyCache{values: map[string][]byte{}}
	path := filepath.Join(t.TempDir(), "framework", "disposable_domains.json")
	d, err := disposable.New(disposable.WithStoragePath(path), disposable.WithCache(cache), disposable.WithCacheTTL(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	entries := []string{"b.example", "a.example", "b.example"}
	if err := d.SaveToStorage(context.Background(), entries); err != nil {
		t.Fatalf("SaveToStorage: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`["b.example","a.example","b.example"]`)
	if !bytes.Equal(data, want) {
		t.Fatalf("the storage file holds %s, want %s", data, want)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("the storage file has mode %v (%v), want 0644", info.Mode().Perm(), err)
	}
	cache.mu.Lock()
	puts := slices.Clone(cache.puts)
	cache.mu.Unlock()
	if len(puts) != 1 || puts[0].key != disposable.DefaultCacheKey || !bytes.Equal(puts[0].value, want) || puts[0].ttl != time.Hour {
		t.Fatalf("the cache received %d puts (%v), want the saved bytes under the default key for an hour", len(puts), puts)
	}
	ctx := context.Background()
	if !d.IsDisposable(ctx, "x@a.example") || d.IsDisposable(ctx, "x@yopmail.com") {
		t.Fatal("the saved list is not the list in use without Bootstrap")
	}
	if left, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); err != nil || len(left) != 0 {
		t.Fatalf("temporary files were left behind: %v (%v)", left, err)
	}
	// Another process would read the same list from the file.
	other := newList(t, nil, disposable.WithStoragePath(path))
	if !slices.Equal(other.Domains(ctx), entries) {
		t.Fatalf("a fresh Domains reads %q, want %q", other.Domains(ctx), entries)
	}
}

// An invalid list is refused before anything is written.
func TestSaveToStorageRefusesInvalidLists(t *testing.T) {
	ctx := context.Background()
	cache := &spyCache{values: map[string][]byte{}}
	d := newList(t, []string{"keep.example"}, disposable.WithCache(cache))
	before, err := os.ReadFile(d.StoragePath())
	if err != nil {
		t.Fatal(err)
	}
	large := make([]string, 2000)
	for i := range large {
		large[i] = strings.Repeat("a", 5000)
	}
	for name, tt := range map[string]struct {
		entries []string
		want    error
	}{
		"empty":          {[]string{}, disposable.ErrEmptyList},
		"an empty entry": {[]string{"a.example", ""}, disposable.ErrInvalidList},
		"over the limit": {large, disposable.ErrTooLarge},
	} {
		if err := d.SaveToStorage(ctx, tt.entries); !errors.Is(err, tt.want) {
			t.Errorf("SaveToStorage(%s) = %v, want %v", name, err, tt.want)
		}
	}
	if after, err := os.ReadFile(d.StoragePath()); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("the storage file changed: %s (%v)", after, err)
	}
	if !d.IsDisposable(ctx, "x@keep.example") || d.IsDisposable(ctx, "x@a.example") {
		t.Fatal("the list in use changed")
	}
	if puts, _ := cache.writes(); puts != 0 {
		t.Fatalf("the cache received %d puts, want none", puts)
	}
	if err := d.SaveToCache(ctx, []string{}); !errors.Is(err, disposable.ErrEmptyList) {
		t.Errorf("SaveToCache(empty) = %v, want ErrEmptyList", err)
	}
}

// Without a storage path there is nothing to save to.
func TestSaveToStorageWithoutStoragePath(t *testing.T) {
	d, err := disposable.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SaveToStorage(context.Background(), []string{"a.example"}); !errors.Is(err, disposable.ErrNoStorage) {
		t.Fatalf("SaveToStorage = %v, want ErrNoStorage", err)
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatalf("FlushStorage = %v, want nil", err)
	}
	if err := d.SaveToCache(context.Background(), []string{""}); err != nil {
		t.Fatalf("SaveToCache without a cache = %v, want nil", err)
	}
	if err := d.FlushCache(context.Background()); err != nil {
		t.Fatalf("FlushCache without a cache = %v, want nil", err)
	}
}

// A cache that cannot be written does not undo the save: the error says so with ErrCacheWrite.
func TestSaveToStorageCacheFailureIsAfterTheSave(t *testing.T) {
	down := errors.New("cache is down")
	cache := &spyCache{values: map[string][]byte{}, putErr: down}
	d := newList(t, []string{"old.example"}, disposable.WithCache(cache))
	err := d.SaveToStorage(context.Background(), []string{"new.example"})
	if !errors.Is(err, disposable.ErrCacheWrite) || !errors.Is(err, down) {
		t.Fatalf("SaveToStorage = %v, want an error wrapping ErrCacheWrite and the cause", err)
	}
	if data, _ := os.ReadFile(d.StoragePath()); string(data) != `["new.example"]` {
		t.Fatalf("the storage file holds %s", data)
	}
	if !d.IsDisposable(context.Background(), "x@new.example") {
		t.Fatal("the saved list is not in use")
	}
}

// A write that fails leaves the previous file and the list as they were.
func TestSaveToStorageWriteFailureKeepsTheOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "domains.json")
	if err := os.WriteFile(path, []byte(`["old.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	d := newList(t, nil, disposable.WithStoragePath(path))
	if err := os.Chmod(filepath.Dir(path), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(path), 0o755) })
	err := d.SaveToStorage(context.Background(), []string{"new.example"})
	if err == nil || errors.Is(err, disposable.ErrCacheWrite) {
		t.Fatalf("SaveToStorage = %v, want a write error", err)
	}
	if data, _ := os.ReadFile(path); string(data) != `["old.example"]` {
		t.Fatalf("the storage file holds %s, want the old list", data)
	}
	if !d.IsDisposable(context.Background(), "x@old.example") || d.IsDisposable(context.Background(), "x@new.example") {
		t.Fatal("the list in use changed")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".*")); len(left) != 0 {
		t.Fatalf("temporary files were left behind: %v", left)
	}
}

// SaveToCache and FlushCache are PHP's saveToCache and flushCache.
func TestSaveToCacheAndFlushCache(t *testing.T) {
	cache := &spyCache{values: map[string][]byte{}}
	d := newList(t, []string{"stored.example"}, disposable.WithCache(cache), disposable.WithCacheKey("lists:disposable"), disposable.WithCacheTTL(48*time.Hour))
	ctx := context.Background()
	if err := d.SaveToCache(ctx, []string{"other.example"}); err != nil {
		t.Fatalf("SaveToCache: %v", err)
	}
	if err := d.SaveToCache(ctx, []string{"replacement.example", ""}); !errors.Is(err, disposable.ErrInvalidList) {
		t.Fatalf("SaveToCache with an empty entry: %v", err)
	}
	if got, ok, err := cache.Get(ctx, d.CacheKey()); err != nil || !ok || string(got) != `["other.example"]` {
		t.Fatalf("cache after invalid save = %q, present %v, err %v", got, ok, err)
	}
	if puts, _ := cache.writes(); puts != 1 {
		t.Fatalf("the cache received %d puts, want 1", puts)
	}
	if d.IsDisposable(ctx, "x@stored.example") {
		t.Fatal("the storage list is in use although the cache holds another")
	}
	if err := d.FlushCache(ctx); err != nil {
		t.Fatalf("FlushCache: %v", err)
	}
	if _, forgets := cache.writes(); forgets != 1 {
		t.Fatalf("the cache received %d forgets, want 1", forgets)
	}
}

func TestFlushStorageAndCacheInEitherOrder(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"storage first", "cache first"} {
		t.Run(name, func(t *testing.T) {
			d := newList(t, []string{"stored.example"}, disposable.WithCache(&spyCache{}))
			if err := d.SaveToCache(ctx, []string{"cached.example"}); err != nil {
				t.Fatal(err)
			}
			assertActive := func(domain string) {
				t.Helper()
				if !d.IsDisposable(ctx, "a@"+domain) {
					t.Fatalf("%s is not active", domain)
				}
			}
			assertActive("cached.example")
			storage := d.FlushStorage
			cache := func() error { return d.FlushCache(ctx) }
			first, second := storage, cache
			if name == "cache first" {
				first, second = cache, storage
			}
			if err := first(); err != nil {
				t.Fatal(err)
			}
			assertActive("cached.example")
			if err := second(); err != nil {
				t.Fatal(err)
			}
			// A cache flush removes the entry only. With storage flushed
			// first, the snapshot reloaded between flushes stays active.
			if name == "storage first" {
				assertActive("cached.example")
			} else {
				assertActive("yopmail.com")
			}
			if err := d.Bootstrap(ctx); err != nil {
				t.Fatal(err)
			}
			assertActive("yopmail.com")
			if d.IsDisposable(ctx, "a@cached.example") || d.IsDisposable(ctx, "a@stored.example") {
				t.Fatal("a flushed list survived bootstrap")
			}
		})
	}
}
