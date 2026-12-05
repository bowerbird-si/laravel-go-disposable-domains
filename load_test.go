package disposable_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// spyCache is a Cache with an in-memory store, failures a test can switch on, and a log of
// what was written.
type spyCache struct {
	mu        sync.Mutex
	values    map[string][]byte
	getErr    error
	putErr    error
	forgetErr error
	puts      []spyPut
	forgets   int
}

type spyPut struct {
	key   string
	value []byte
	ttl   time.Duration
}

func (c *spyCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.getErr != nil {
		return nil, false, c.getErr
	}
	value, ok := c.values[key]
	return slices.Clone(value), ok, nil
}

func (c *spyCache) Put(_ context.Context, key string, value []byte, ttl time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.putErr != nil {
		return c.putErr
	}
	c.puts = append(c.puts, spyPut{key: key, value: slices.Clone(value), ttl: ttl})
	if c.values == nil {
		c.values = map[string][]byte{}
	}
	c.values[key] = slices.Clone(value)
	return nil
}

func (c *spyCache) Forget(_ context.Context, key string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.forgetErr != nil {
		return c.forgetErr
	}
	delete(c.values, key)
	c.forgets++
	return nil
}

func (c *spyCache) writes() (puts int, forgets int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.puts), c.forgets
}

// newStored returns a Domains with the given entries in its storage file, no refresh, and the
// options on top.
func newStored(t *testing.T, entries []string, opts ...disposable.Option) *disposable.Domains {
	t.Helper()
	return newList(t, entries, opts...)
}

// The list comes from the cache when it holds one, else from the storage file, else from the
// bundled list: PHP's bootstrap.
func TestLoadOrder(t *testing.T) {
	ctx := context.Background()
	t.Run("cache first", func(t *testing.T) {
		cache := &spyCache{values: map[string][]byte{"disposable_email:domains": []byte(`["cached.example"]`)}}
		d := newStored(t, []string{"stored.example"}, disposable.WithCache(cache))
		for email, want := range map[string]bool{"x@cached.example": true, "x@stored.example": false, "x@yopmail.com": false} {
			if got := d.IsDisposable(ctx, email); got != want {
				t.Errorf("IsDisposable(%q) = %v, want %v", email, got, want)
			}
		}
		if got := d.Domains(ctx); !slices.Equal(got, []string{"cached.example"}) {
			t.Errorf("Domains() = %q, want the cached list", got)
		}
	})
	t.Run("storage when the cache is empty", func(t *testing.T) {
		cache := &spyCache{values: map[string][]byte{}}
		d := newStored(t, []string{"stored.example"}, disposable.WithCache(cache), disposable.WithCacheKey("other:key"))
		for email, want := range map[string]bool{"x@stored.example": true, "x@yopmail.com": false} {
			if got := d.IsDisposable(ctx, email); got != want {
				t.Errorf("IsDisposable(%q) = %v, want %v", email, got, want)
			}
		}
		if puts, _ := cache.writes(); puts != 0 {
			t.Errorf("the cache received %d writes from a load, want none", puts)
		}
	})
	t.Run("bundled without a storage file", func(t *testing.T) {
		d := newList(t, nil)
		for email, want := range map[string]bool{"x@yopmail.com": true, "x@stored.example": false} {
			if got := d.IsDisposable(ctx, email); got != want {
				t.Errorf("IsDisposable(%q) = %v, want %v", email, got, want)
			}
		}
	})
}

// A cached value that is no list is removed and the storage file is read, as PHP flushes a
// string or an empty array it finds in the cache.
func TestInvalidCacheValueIsForgotten(t *testing.T) {
	for name, value := range map[string][]byte{
		"a JSON string, as an old version stored": []byte(`"foo"`),
		"an empty array":       []byte(`[]`),
		"an array with a null": []byte(`[null,"x.example"]`),
		"not even JSON":        []byte(`not json`),
	} {
		t.Run(name, func(t *testing.T) {
			cache := &spyCache{values: map[string][]byte{"disposable_email:domains": value}}
			d := newStored(t, []string{"stored.example"}, disposable.WithCache(cache))
			ctx := context.Background()
			if !d.IsDisposable(ctx, "x@stored.example") || d.IsDisposable(ctx, "x@yopmail.com") {
				t.Fatal("the storage list is not in use")
			}
			if puts, forgets := cache.writes(); forgets != 1 || puts != 0 {
				t.Fatalf("the cache saw %d forgets and %d puts, want 1 and 0", forgets, puts)
			}
		})
	}
	t.Run("reported as invalid by the adapter", func(t *testing.T) {
		cache := &spyCache{getErr: disposable.ErrInvalidList}
		d := newStored(t, []string{"stored.example"}, disposable.WithCache(cache))
		if !d.IsDisposable(context.Background(), "x@stored.example") {
			t.Fatal("the storage list is not in use")
		}
		if _, forgets := cache.writes(); forgets != 1 {
			t.Fatalf("the cache saw %d forgets, want 1", forgets)
		}
	})
}

// A cache the process cannot read is an error, not a reason to lose the list: the first load
// takes the storage file, a refresh keeps the current list.
func TestCacheReadError(t *testing.T) {
	down := errors.New("cache is down")
	cache := &spyCache{values: map[string][]byte{}, getErr: down}
	var reported []error
	d := newStored(t, []string{"first.example"},
		disposable.WithCache(cache),
		disposable.WithRefreshInterval(time.Nanosecond),
		disposable.WithErrorHandler(func(_ context.Context, err error) { reported = append(reported, err) }))
	ctx := context.Background()
	if err := d.Bootstrap(ctx); !errors.Is(err, down) {
		t.Fatalf("Bootstrap error = %v, want one wrapping the cache failure", err)
	}
	if !d.IsDisposable(ctx, "x@first.example") {
		t.Fatal("the storage list is not in use after a failed cache read")
	}
	if err := os.WriteFile(d.StoragePath(), []byte(`["second.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if d.IsDisposable(ctx, "x@second.example") || !d.IsDisposable(ctx, "x@first.example") {
		t.Fatal("a refresh replaced the current list although the cache could not be read")
	}
	if len(reported) != 1 || !errors.Is(reported[0], down) {
		t.Fatalf("the handler received %d errors (%v), want one about the cache failure", len(reported), reported)
	}
	cache.mu.Lock()
	cache.getErr = nil
	cache.mu.Unlock()
	if !d.IsDisposable(ctx, "x@second.example") {
		t.Fatal("the list did not reload once the cache answered again")
	}
}

// Bootstrap reloads at once; without it a list with no refresh interval keeps what it loaded.
func TestBootstrapReloads(t *testing.T) {
	d := newStored(t, []string{"first.example"})
	ctx := context.Background()
	if !d.IsDisposable(ctx, "x@first.example") {
		t.Fatal("the stored list is not in use")
	}
	if err := os.WriteFile(d.StoragePath(), []byte(`["second.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if d.IsDisposable(ctx, "x@second.example") {
		t.Fatal("the list reloaded without Bootstrap or a refresh interval")
	}
	if err := d.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if !d.IsDisposable(ctx, "x@second.example") || d.IsDisposable(ctx, "x@first.example") {
		t.Fatal("Bootstrap did not reload the storage file")
	}
}

// A storage file that is not a valid list is an error once, and the bundled list is used: PHP
// threw a TypeError on every request, or loaded an empty list that let every address pass.
func TestInvalidStorageFallsBackToBundled(t *testing.T) {
	for name, content := range map[string][]byte{
		"not JSON":  []byte(`not json`),
		"a string":  []byte(`"foo"`),
		"an object": []byte(`{"a":"yopmail.com"}`),
		"empty":     []byte(`[]`),
		"a null":    []byte(`[null]`),
		"too large": bytes.Repeat([]byte(`["a.example"],`), disposable.MaxListBytes/13+1),
	} {
		t.Run(name, func(t *testing.T) {
			var reported []error
			d := newList(t, nil, disposable.WithErrorHandler(func(_ context.Context, err error) { reported = append(reported, err) }))
			if err := os.WriteFile(d.StoragePath(), content, 0o644); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			for range 2 {
				if err := d.Bootstrap(ctx); err == nil {
					t.Fatal("Bootstrap reported no error for an invalid storage file")
				}
			}
			if !d.IsDisposable(ctx, "x@yopmail.com") || d.IsDisposable(ctx, "x@gmail.com") {
				t.Fatal("the bundled list is not in use")
			}
			if len(reported) != 0 {
				t.Fatalf("the handler received %d errors from Bootstrap, which returns them itself", len(reported))
			}
			// A check that reloads reports the same failure once.
			if err := os.WriteFile(filepath.Join(filepath.Dir(d.StoragePath()), "other"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			d2 := newList(t, nil, disposable.WithStoragePath(d.StoragePath()), disposable.WithRefreshInterval(time.Nanosecond), disposable.WithErrorHandler(func(_ context.Context, err error) { reported = append(reported, err) }))
			for range 3 {
				d2.IsDisposable(ctx, "x@yopmail.com")
			}
			if len(reported) != 1 {
				t.Fatalf("the handler received %d errors for the same failure, want 1", len(reported))
			}
			// Once the file is a list again the list follows it and the next failure would be reported.
			if err := os.WriteFile(d.StoragePath(), []byte(`["fixed.example"]`), 0o644); err != nil {
				t.Fatal(err)
			}
			if !d2.IsDisposable(ctx, "x@fixed.example") {
				t.Fatal("the list did not recover")
			}
			if err := os.WriteFile(d.StoragePath(), []byte(`nope`), 0o644); err != nil {
				t.Fatal(err)
			}
			d2.IsDisposable(ctx, "x@fixed.example")
			if len(reported) != 2 {
				t.Fatalf("a failure after a recovery is not reported: %d reports, want 2", len(reported))
			}
		})
	}
}

// The whitelist is applied to the list wherever it comes from.
func TestWhitelistAppliesToEverySource(t *testing.T) {
	ctx := context.Background()
	check := func(t *testing.T, d *disposable.Domains) {
		t.Helper()
		if d.IsDisposable(ctx, "x@yopmail.com") || d.IsDisposable(ctx, "x@mailinator.com") {
			t.Fatal("a whitelisted domain is disposable")
		}
		if slices.Contains(d.Domains(ctx), "yopmail.com") || slices.Contains(d.Domains(ctx), "mailinator.com") {
			t.Fatalf("Domains() still holds a whitelisted entry: %d entries", len(d.Domains(ctx)))
		}
	}
	t.Run("bundled", func(t *testing.T) {
		check(t, newList(t, nil, disposable.WithWhitelist("yopmail.com", "MAILINATOR.com")))
	})
	t.Run("storage", func(t *testing.T) {
		check(t, newStored(t, []string{"yopmail.com", "mailinator.com", "keep.example"}, disposable.WithWhitelist("yopmail.com", "mailinator.com")))
	})
	t.Run("cache", func(t *testing.T) {
		cache := &spyCache{values: map[string][]byte{"disposable_email:domains": []byte(`["yopmail.com","mailinator.com","keep.example"]`)}}
		check(t, newStored(t, []string{"yopmail.com"}, disposable.WithCache(cache), disposable.WithWhitelist("yopmail.com", "mailinator.com")))
	})
	t.Run("saved", func(t *testing.T) {
		d := newList(t, nil, disposable.WithWhitelist("yopmail.com"))
		if err := d.SaveToStorage(ctx, []string{"yopmail.com", "keep.example"}); err != nil {
			t.Fatal(err)
		}
		check(t, d)
	})
}

// FlushStorage removes the file and the next check goes back to the bundled list.
func TestFlushStorageReloads(t *testing.T) {
	d := newStored(t, []string{"stored.example"})
	ctx := context.Background()
	if !d.IsDisposable(ctx, "x@stored.example") {
		t.Fatal("the stored list is not in use")
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatalf("FlushStorage: %v", err)
	}
	if _, err := os.Stat(d.StoragePath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the storage file still exists: %v", err)
	}
	if d.IsDisposable(ctx, "x@stored.example") || !d.IsDisposable(ctx, "x@yopmail.com") {
		t.Fatal("the bundled list is not in use after FlushStorage")
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatalf("FlushStorage on a missing file: %v", err)
	}
}

// Options take a copy of what they are given, and getters return copies.
func TestSettingsAreCopies(t *testing.T) {
	whitelist := []string{"yopmail.com"}
	sources := []string{"https://lists.example/a.json"}
	d, err := disposable.New(disposable.WithWhitelist(whitelist...), disposable.WithSources(sources...))
	if err != nil {
		t.Fatal(err)
	}
	whitelist[0] = "changed.example"
	sources[0] = "changed"
	if got := d.Whitelist(); !slices.Equal(got, []string{"yopmail.com"}) {
		t.Errorf("Whitelist() = %q", got)
	}
	if got := d.Sources(); !slices.Equal(got, []string{"https://lists.example/a.json"}) {
		t.Errorf("Sources() = %q", got)
	}
	got := d.Whitelist()
	got[0] = "changed.example"
	if d.Whitelist()[0] != "yopmail.com" {
		t.Error("Whitelist() returned the slice the service holds")
	}
	if d.StoragePath() != "" || d.CacheKey() != disposable.DefaultCacheKey || d.IncludeSubdomains() {
		t.Error("the defaults are not what the documentation says")
	}
}
