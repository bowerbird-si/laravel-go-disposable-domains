package laraveldisposable

import (
	"bytes"
	"context"
	"testing"
	"time"

	"go.laravel.com/cache"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// FuzzCacheBridge puts whatever may be in a cache store in front of the bridge and the service
// that reads through it: a valid list is used, anything else is flushed and ignored, and nothing
// panics. The bridge hands the bytes on whole, so the size limit is applied before a decode.
func FuzzCacheBridge(f *testing.F) {
	for _, seed := range [][]byte{[]byte(`["a.example"]`), []byte(`[]`), []byte(`"foo"`), []byte(`not json`), []byte(`{"a":1}`), []byte(`[null]`), {}} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value []byte) {
		b := cacheBridge{fixed: cache.New(cache.NewMemoryStore(), "prefix"), prefix: "prefix"}
		ctx := context.Background()
		if len(value) > 0 {
			if err := b.Put(ctx, "key", value, time.Hour); err != nil {
				t.Skip()
			}
		}
		got, ok, err := b.Get(ctx, "key")
		switch {
		case len(value) == 0:
			if ok || got != nil || err != nil {
				t.Fatalf("an absent value reads as %q, %v, %v", got, ok, err)
			}
		case !ok || !bytes.Equal(got, value) || err != nil:
			t.Fatalf("the stored value reads back as %q, %v, %v", got, ok, err)
		}
		d, err := disposable.New(disposable.WithCache(b), disposable.WithRefreshInterval(0))
		if err != nil {
			t.Fatal(err)
		}
		loadErr := d.Bootstrap(ctx)
		if _, parseErr := disposable.Parse(value); parseErr == nil && loadErr != nil {
			t.Fatalf("a valid cached list is not used: %v", loadErr)
		}
		if err := b.Forget(ctx, "key"); err != nil {
			t.Fatalf("Forget: %v", err)
		}
		if _, ok, err := b.Get(ctx, "key"); ok || err != nil {
			t.Fatalf("the value is still there after Forget: %v, %v", ok, err)
		}
	})
}
