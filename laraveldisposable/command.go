package laraveldisposable

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/console"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// updateLock is how long a running disposable:update holds the lock that stops a second one
// over the same cache, and updateRenewEvery how often the command extends it while it runs. An
// update that takes longer is protected as long as the renewals succeed; one that loses the
// lock does not save. They are variables for the tests.
var (
	updateLock       = 10 * time.Minute
	updateRenewEvery = updateLock / 3
)

// updateLockName is the lock's name on the cache store.
const updateLockName = "disposable-domains:update"

// updateCommand is disposable:update. Register installs it; the command holds the service it
// was built with, so the list it saves is the list the application checks with.
type updateCommand struct {
	domains *disposable.Domains
	// store is the cache store the list is published to, the one the lock is taken on: ""
	// or "default" is the application's default store.
	store string
	// shared says the list is published to a cache other processes read.
	shared bool
}

func (*updateCommand) Name() string { return "disposable:update" }

func (*updateCommand) Description() string {
	return "Updates to the latest disposable email domains list"
}

// lease is the lock a shared update holds. A local one has none, a nil lease.
type lease struct {
	lock  *cache.AtomicLock
	store string
	// lost is set when a renewal failed: another update may be running.
	lost atomic.Bool
}

// call runs one lock operation. The framework panics when the cache store cannot be resolved;
// that becomes an error naming the store.
func (l *lease) call(op func() (bool, error)) (ok bool, err error) {
	defer func() {
		if failed := recover(); failed != nil {
			ok, err = false, fmt.Errorf("laraveldisposable: cannot resolve the cache store %q: %v", cmp.Or(l.store, "default"), failed)
		}
	}()
	return op()
}

// held reports whether this update still holds the lock. A nil lease is always held.
func (l *lease) held(ctx context.Context) (bool, error) {
	if l == nil {
		return true, nil
	}
	if l.lost.Load() {
		return false, nil
	}
	return l.call(func() (bool, error) { return l.lock.IsOwned(ctx) })
}

// renew extends the lock until stop is called, and marks it lost when a renewal fails. It
// returns at once; the goroutine it started ends with stop or with the context.
func (l *lease) renew(ctx context.Context) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(updateRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				ok, err := l.call(func() (bool, error) { return l.lock.Refresh(ctx) })
				if err != nil || !ok {
					l.lost.Store(true)
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// Run fetches the sources and saves the merged list, with the output of PHP's command. Over a
// shared cache it holds a lock on the cache store the list is published to, so two updates
// cannot publish their lists in opposite orders. The lock is renewed while the update runs; an
// update that loses it stops before it saves.
func (c *updateCommand) Run(ctx context.Context, out *console.Console) error {
	if !c.shared {
		return c.update(ctx, out, nil)
	}
	current := &lease{store: c.store}
	current.lock = (&cache.Cache{}).Lock(updateLockName, updateLock)
	if c.store != "" && c.store != "default" {
		current.lock = cache.Use(c.store).Lock(updateLockName, updateLock)
	}
	acquired, err := current.call(func() (bool, error) { return current.lock.Acquire(ctx) })
	if err != nil {
		out.Errorf("Could not lock the update: %v", err)
		return console.Exit(1)
	}
	if !acquired {
		out.Error("Another disposable:update is already running.")
		return console.Exit(1)
	}
	stop := current.renew(ctx)
	runErr := c.update(ctx, out, current)
	stop()
	// The release comes after the output, so what was printed is the update's own outcome. A
	// release that fails leaves the lock to expire.
	_, releaseErr := current.call(func() (bool, error) { return current.lock.Release(ctx) })
	if runErr == nil && releaseErr != nil {
		out.Warnf("The update is saved, but the update lock was not released: %v. It expires in %s.", releaseErr, updateLock)
	}
	return runErr
}

// update is the command's work. With a lease, it checks that the lock is still held before
// the list is saved.
func (c *updateCommand) update(ctx context.Context, out *console.Console, current *lease) error {
	out.Line("Fetching from source...")
	entries, err := c.domains.Fetch(ctx)
	if err != nil {
		if errors.Is(err, disposable.ErrNoSources) {
			out.Error("No sources are configured: set DISPOSABLE_SOURCES.")
		} else {
			out.Error(err.Error())
		}
		return console.Exit(1)
	}
	held, err := current.held(ctx)
	if err != nil {
		out.Errorf("The update lock could not be checked: %v. Nothing was saved.", err)
		return console.Exit(1)
	}
	if !held {
		out.Error("The lock on the update was lost: another update may be running. Nothing was saved.")
		return console.Exit(1)
	}
	out.Line("Saving response to storage...")
	err = c.domains.SaveToStorage(ctx, entries)
	switch {
	case err == nil:
	case errors.Is(err, disposable.ErrCacheWrite):
		out.Errorf("The list is saved in %s, but the cache was not updated: %v", c.domains.StoragePath(), err)
		return console.Exit(1)
	default:
		out.Errorf("Could not write to storage (%s)! %v", c.domains.StoragePath(), err)
		return console.Exit(1)
	}
	out.Success("Disposable domains list updated successfully.")
	out.Verbosef("Saved %d domains to %s.", len(entries), c.domains.StoragePath())
	return nil
}
