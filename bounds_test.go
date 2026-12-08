package disposable_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// A string over MaxEmailBytes is not an address: IsDisposable answers false without reading it,
// and IsNotDisposable and IsIndisposable answer true. The address one byte over the bound has
// one byte more in its local part and ends at the same listed domain as the one at the bound,
// so only the bound keeps it from being disposable.
func TestEmailBound(t *testing.T) {
	d := newList(t, []string{"yopmail.com"})
	ctx := context.Background()
	padded := strings.Repeat("a", disposable.MaxEmailBytes-len("@yopmail.com")) + "@yopmail.com"
	if !d.IsDisposable(ctx, padded) || d.IsNotDisposable(ctx, padded) || d.IsIndisposable(ctx, padded) {
		t.Fatalf("an address of exactly %d bytes on a listed domain is not disposable", disposable.MaxEmailBytes)
	}
	over := "a" + padded
	if d.IsDisposable(ctx, over) || !d.IsNotDisposable(ctx, over) || !d.IsIndisposable(ctx, over) {
		t.Fatalf("an address of %d bytes is checked; the bound is %d", len(over), disposable.MaxEmailBytes)
	}
}

// An entry whose key would be over MaxEntryBytes can never match; it stays in the list as stored.
func TestEntryBound(t *testing.T) {
	long := strings.Repeat("a", disposable.MaxEntryBytes+1)
	entries := []string{long, "keep.example"}
	d := newList(t, entries)
	ctx := context.Background()
	if d.IsDisposable(ctx, "x@"+long) {
		t.Fatal("an entry over MaxEntryBytes was matched")
	}
	if got := d.Domains(ctx); len(got) != 2 || got[0] != long {
		t.Fatalf("Domains() = %d entries; the long entry must stay as stored", len(got))
	}
}

// The scenario of the release audit: the cache still serves the previous list after it refused
// the new one. The saved list must stay in use in the process that saved it.
func TestSavedListSurvivesACacheThatRefusedIt(t *testing.T) {
	cache := &spyCache{values: map[string][]byte{"disposable_email:domains": []byte(`["old.example"]`)}}
	d := newList(t, nil, disposable.WithCache(cache), disposable.WithRefreshInterval(time.Nanosecond))
	ctx := context.Background()
	if !d.IsDisposable(ctx, "x@old.example") {
		t.Fatal("the cached list is not in use")
	}
	cache.mu.Lock()
	cache.putErr = errors.New("cache is read-only")
	cache.mu.Unlock()
	if err := d.SaveToStorage(ctx, []string{"new.example"}); !errors.Is(err, disposable.ErrCacheWrite) {
		t.Fatalf("SaveToStorage = %v, want ErrCacheWrite", err)
	}
	for range 3 {
		if !d.IsDisposable(ctx, "x@new.example") || d.IsDisposable(ctx, "x@old.example") {
			t.Fatal("a refresh brought the old cached list back over the saved list")
		}
	}
	// Once a write reaches the cache again, the cache is read again.
	cache.mu.Lock()
	cache.putErr = nil
	cache.mu.Unlock()
	if err := d.SaveToCache(ctx, []string{"third.example"}); err != nil {
		t.Fatal(err)
	}
	if !d.IsDisposable(ctx, "x@third.example") {
		t.Fatal("the cache is not read after a write reached it")
	}
}

// FlushStorage takes the lock of the write path, so it cannot interleave with a save. The race
// detector watches this run; the end state is the last save's.
func TestFlushStorageRacesWithSaves(t *testing.T) {
	d := newList(t, []string{"start.example"})
	ctx := context.Background()
	var group sync.WaitGroup
	for i := range 4 {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			for range 25 {
				switch i % 2 {
				case 0:
					_ = d.SaveToStorage(ctx, []string{"a.example", "b.example"})
				default:
					_ = d.FlushStorage()
				}
			}
		}(i)
	}
	group.Wait()
	if err := d.SaveToStorage(ctx, []string{"final.example"}); err != nil {
		t.Fatal(err)
	}
	if !d.IsDisposable(ctx, "x@final.example") {
		t.Fatal("the last save is not in use")
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatal(err)
	}
	if d.IsDisposable(ctx, "x@final.example") {
		t.Fatal("the list is in use after its file was flushed")
	}
}

// A typed nil dependency is refused at construction like a nil one, or means "none" where nil
// means none; it never panics later.
func TestTypedNilDependencies(t *testing.T) {
	ctx := context.Background()
	var fetcher disposable.FetcherFunc
	if _, err := disposable.New(disposable.WithFetcher(fetcher)); err == nil {
		t.Error("New accepted a typed nil fetcher")
	}
	var resolver disposable.MXResolverFunc
	if _, err := disposable.New(disposable.WithMXResolver(resolver)); err == nil {
		t.Error("New accepted a typed nil resolver")
	}
	var cache *spyCache
	d, err := disposable.New(disposable.WithCache(cache), disposable.WithStoragePath(t.TempDir()+"/disposable_domains.json"))
	if err != nil || !d.IsDisposable(ctx, "x@yopmail.com") {
		t.Fatalf("a typed nil cache must mean no cache: %v", err)
	}
	var client *http.Client
	if _, err := disposable.NewDefaultFetcher(disposable.WithHTTPClient(client)); err == nil {
		t.Error("NewDefaultFetcher accepted a typed nil client")
	}
	if _, err := disposable.New(disposable.WithErrorHandler(nil)); err == nil {
		t.Error("New accepted a nil error handler")
	}
}
