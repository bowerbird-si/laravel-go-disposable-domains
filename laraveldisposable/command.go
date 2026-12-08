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

// updateLock is how long a running disposable:update holds the lock on the cache store, and
// updateRenewEvery how often the command extends it while it runs. They are variables for the
// tests.
var (
	updateLock       = 10 * time.Minute
	updateRenewEvery = updateLock / 3
)

// updateLockName is the lock's name on the cache store. The cache key must not be the same.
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
//
// The lock is a cooperation between updates, not a fence: it stops a second update that starts
// while one is running, and an update that finds it has lost the lock, before it saves or after
// it saved. It cannot order two updates that both reached their save, so where the order of
// the lists matters one scheduler runs the update.
type lease struct {
	lock  *cache.AtomicLock
	store string
	// lost is set when a renewal failed: another update may be running.
	lost atomic.Bool
}

// call runs one lock operation. Each one reads the store from its writer, so an owner read is
// not answered by a stale replica, ends after cacheTimeout, and turns the framework's panic
// over a store that cannot be resolved into an error naming the store.
func (l *lease) call(ctx context.Context, op func(context.Context) (bool, error)) (ok bool, err error) {
	ctx, cancel := cacheContext(ctx)
	defer cancel()
	defer func() {
		if failed := recover(); failed != nil {
			ok, err = false, fmt.Errorf("laraveldisposable: cannot resolve the cache store %q: %v", cmp.Or(l.store, "default"), failed)
		}
	}()
	return op(ctx)
}

// held reports whether this update still holds the lock. A nil lease is always held.
func (l *lease) held(ctx context.Context) (bool, error) {
	if l == nil {
		return true, nil
	}
	if l.lost.Load() {
		return false, nil
	}
	return l.call(ctx, l.lock.IsOwned)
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
				ok, err := l.call(ctx, l.lock.Refresh)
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

// release frees the lock after the command's output, whatever the update's outcome was. A
// release that fails is reported and leaves the lock to expire.
func (l *lease) release(ctx context.Context, out *console.Console) {
	_, err := l.call(ctx, func(ctx context.Context) (bool, error) { return l.lock.Release(ctx) })
	if err != nil {
		out.Warnf("The update lock was not released: %v. It expires within %s.", err, updateLock)
	}
}

// Run fetches the sources and saves the merged list, with the output of PHP's command. Over a
// shared cache the update holds a lock on the cache store the list is published to, renewed
// while it runs. An update that finds the lock lost saves nothing; one that finds it lost after
// the save removes the cached list, so the next check reads the storage file.
func (c *updateCommand) Run(ctx context.Context, out *console.Console) error {
	if !c.shared {
		return c.update(ctx, out, nil)
	}
	// A store that cannot hold the list is refused before anything is fetched.
	if _, _, err := oneStore(ctx, c.store); err != nil {
		out.Errorf("Could not lock the update: %v", err)
		return console.Exit(1)
	}
	current := &lease{store: c.store}
	current.lock = (&cache.Cache{}).Lock(updateLockName, updateLock)
	if c.store != "" && c.store != "default" {
		current.lock = cache.Use(c.store).Lock(updateLockName, updateLock)
	}
	acquired, err := current.call(ctx, current.lock.Acquire)
	if err != nil {
		out.Errorf("Could not lock the update: %v", err)
		return console.Exit(1)
	}
	if !acquired {
		out.Error("Another disposable:update is already running.")
		return console.Exit(1)
	}
	// A store that acquires a lock and reports no owner keeps none, as the discard store does
	// not: there is nothing to renew or to lose, so the update runs without a lock.
	owned, err := current.held(ctx)
	if err != nil {
		out.Errorf("Could not lock the update: %v", err)
		return console.Exit(1)
	}
	if !owned {
		out.Verbose("The cache store keeps no lock: this update runs without one.")
		return c.update(ctx, out, nil)
	}
	stop := current.renew(ctx)
	defer stop()
	defer current.release(ctx, out) // Also after a panic in a fetcher or in the output.
	return c.update(ctx, out, current)
}

// update is the command's work. With a lease, the lock is checked before the save and after it.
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
	// The lock can change hands while the save runs, and the check before it does not cover
	// that. The cache may then hold a list older than the file: it is removed, so the next
	// check reads the storage file, which holds the latest save.
	held, err = current.held(ctx)
	if err != nil {
		out.Warnf("The update lock could not be checked after the save: %v.", err)
	} else if !held {
		if forgotten := c.domains.FlushCache(ctx); forgotten != nil {
			out.Errorf("The lock on the update was lost while it saved, and the cached list could not be removed: %v.", forgotten)
		} else {
			out.Error("The lock on the update was lost while it saved: another update may have run. The cached list was removed, so the next check reads the storage file.")
		}
		out.Error("Run updates from one scheduler.")
		return console.Exit(1)
	}
	out.Success("Disposable domains list updated successfully.")
	out.Verbosef("Saved %d domains to %s.", len(entries), c.domains.StoragePath())
	return nil
}
