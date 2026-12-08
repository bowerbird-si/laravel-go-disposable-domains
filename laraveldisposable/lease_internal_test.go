package laraveldisposable

import (
	"context"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/laraveltest"
)

// lockContext returns the context of an application on its default cache store.
func lockContext(t *testing.T) context.Context {
	t.Helper()
	cfg := laraveltest.Config()
	cfg.App.BasePath = t.TempDir()
	app, err := laravel.New(laravel.Options{Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app.Context(context.Background())
}

// shortenLock makes the update lock live ttl for the test and restores it after.
func shortenLock(t *testing.T, ttl, renewEvery time.Duration) {
	t.Helper()
	previousLock, previousRenew := updateLock, updateRenewEvery
	updateLock, updateRenewEvery = ttl, renewEvery
	t.Cleanup(func() { updateLock, updateRenewEvery = previousLock, previousRenew })
}

// acquire takes the update lock on the default store of the application in ctx.
func acquire(t *testing.T, ctx context.Context) *lease {
	t.Helper()
	current := &lease{lock: (&cache.Cache{}).Lock(updateLockName, updateLock)}
	if ok, err := current.call(ctx, current.lock.Acquire); err != nil || !ok {
		t.Fatalf("acquiring the lock: %v", err)
	}
	return current
}

// renew extends the lock while an update runs, well past the lock's lifetime. When another
// owner takes the lock, the renewal gives up and the lease reports the lock lost.
func TestLeaseRenewsTheLock(t *testing.T) {
	const ttl = 60 * time.Millisecond
	shortenLock(t, ttl, 10*time.Millisecond)
	ctx := lockContext(t)
	current := acquire(t, ctx)
	stop := current.renew(ctx)
	defer stop()
	time.Sleep(3 * ttl)
	if held, err := current.held(ctx); err != nil || !held {
		t.Fatalf("the lock is not held after three lifetimes: held %v, %v", held, err)
	}
	if locked, err := cache.Lock(updateLockName, time.Minute).IsLocked(ctx); err != nil || !locked {
		t.Fatalf("the lock is not locked on the store: %v, %v", locked, err)
	}

	// Another owner takes the lock: the next renewal fails.
	other := cache.Lock(updateLockName, time.Minute)
	if err := other.ForceRelease(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := other.Acquire(ctx); err != nil || !ok {
		t.Fatalf("taking the lock as another owner: %v", err)
	}
	time.Sleep(5 * updateRenewEvery)
	if held, err := current.held(ctx); err != nil || held {
		t.Fatalf("the lease reports the lock held: %v, %v", held, err)
	}
}

// A store that cannot be resolved is an error, not a panic: the framework panics on it.
func TestLeaseReportsAnUnknownStore(t *testing.T) {
	ctx := lockContext(t)
	current := &lease{store: "no-such-store", lock: cache.Use("no-such-store").Lock(updateLockName, time.Minute)}
	ok, err := current.call(ctx, current.lock.Acquire)
	if ok || err == nil || !strings.Contains(err.Error(), `cannot resolve the cache store "no-such-store"`) {
		t.Fatalf("acquiring on an unknown store = %v, %v, want an error naming the store", ok, err)
	}
}

// A nil lease is always held: a local update has no lock to lose.
func TestNilLeaseIsHeld(t *testing.T) {
	var current *lease
	if held, err := current.held(context.Background()); err != nil || !held {
		t.Fatalf("a nil lease is not held: %v, %v", held, err)
	}
}
