package laraveldisposable

import (
	"bytes"
	"context"
	"slices"
	"testing"
	"time"

	"go.laravel.com/cache"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// FuzzCacheBridge puts whatever may be in a cache store in front of the bridge and the service
// that reads through it, under the key the service reads. One service stands for a process
// that already holds a list: a valid value replaces it and stays in the cache, an invalid one
// is removed and the bundled list takes over, and nothing panics.
func FuzzCacheBridge(f *testing.F) {
	for _, seed := range [][]byte{[]byte(`["a.example"]`), []byte(`[]`), []byte(`"foo"`), []byte(`not json`), []byte(`{"a":1}`), []byte(`[null]`), {}} {
		f.Add(seed)
	}
	// The JSON is valid, including its trailing whitespace, but over the cache limit.
	large := append([]byte(`["a.example"]`), bytes.Repeat([]byte{' '}, 8<<20)...)
	f.Add(large)
	key := disposable.DefaultCacheKey
	b := cacheBridge{fixed: cache.New(cache.NewMemoryStore(), "prefix"), prefix: "prefix"}
	d, err := disposable.New(disposable.WithCache(b), disposable.WithRefreshInterval(0))
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, value []byte) {
		ctx := context.Background()
		if value == nil {
			value = []byte{} // The store distinguishes an empty value from an absent key.
		}
		if err := b.Put(ctx, key, value, time.Hour); err != nil {
			t.Fatal(err)
		}
		if len(value) <= 8<<20 {
			if got, ok, err := b.Get(ctx, key); !ok || err != nil || !bytes.Equal(got, value) {
				t.Fatalf("seeded cache value: present %v, error %v", ok, err)
			}
		}
		if loadErr := d.Bootstrap(ctx); loadErr != nil {
			t.Fatalf("Bootstrap: %v", loadErr)
		}
		// The state of the cache is read before anything else touches it.
		cached, ok, cacheErr := b.Get(ctx, key)
		want, parseErr := disposable.Parse(value)
		switch {
		case parseErr == nil && len(value) <= 8<<20:
			// A valid list is the list in use, and it is left in the cache.
			if !ok || cacheErr != nil || !bytes.Equal(cached, value) {
				t.Fatalf("a valid cached list reads back as present %v, error %v", ok, cacheErr)
			}
			if !slices.Equal(d.Domains(ctx), want) {
				t.Fatalf("a valid cached list is not the list in use")
			}
		default:
			// An invalid value is removed, and the bundled list is used.
			if ok || cacheErr != nil {
				t.Fatalf("an invalid cached value is still there: present %v, error %v", ok, cacheErr)
			}
			if len(d.Domains(ctx)) != disposable.BundledEntries {
				t.Fatalf("the bundled list is not in use after an invalid cached value")
			}
		}
	})
}
