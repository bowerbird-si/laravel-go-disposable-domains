package disposable

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
)

// At most maxConcurrentLookups lookups run at once; one more fails open without a lookup.
func TestCheckMXConcurrencyLimit(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, maxConcurrentLookups)
	var extra atomic.Int32
	resolver := MXResolverFunc(func(ctx context.Context, name string) ([]*net.MX, error) {
		if name == "extra.example" {
			extra.Add(1)
		}
		started <- struct{}{}
		<-release
		return nil, nil
	})
	d, err := New(WithMXResolver(resolver), WithRefreshInterval(0))
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range maxConcurrentLookups {
		group.Add(1)
		go func() {
			defer group.Done()
			d.IsDisposable(context.Background(), "u@holder.example", CheckMX())
		}()
	}
	for range maxConcurrentLookups {
		<-started
	}
	if d.IsDisposable(context.Background(), "u@extra.example", CheckMX()) {
		t.Error("the extra lookup was disposable")
	}
	if extra.Load() != 0 {
		t.Errorf("the resolver ran %d times beyond the limit, want never", extra.Load())
	}
	close(release)
	group.Wait()
}
