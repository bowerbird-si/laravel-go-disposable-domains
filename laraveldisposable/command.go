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
// it saved. It cannot order two updates that both reached their save, so where the order of the
// lists matters one scheduler runs the update.
type lease struct {
	lock  *cache.AtomicLock
	store string
	// lost is set when a renewal failed: another update may be running.
	lost atomic.Bool
}

// call runs one lock operation. Each one reads the store from the writer, so an owner read is
// not answered by a stale replica, and ends after cacheTimeout unless the store ignores it. The
// framework's panic over a store that cannot be resolved becomes an error that names the store
// and nothing else: the panic's text repeats the store's configuration.
func (l *lease) call(ctx context.Context, op func(context.Context) (bool, error)) (ok bool, err error) {
	ctx, cancel := cacheContext(ctx)
	defer cancel()
	defer func() {
		if failed := recover(); failed != nil {
			ok, err = false, fmt.Errorf("laraveldisposable: cannot resolve the cache store %q", cmp.Or(l.store, "default"))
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

// release frees the lock once renewal has stopped. It is called after the command's output,
// whatever the update's outcome was. The store's release gets a context that ends after
// cacheTimeout, and the command waits for the answer for as long: a store that ignores the
// context leaves a goroutine behind, not a command that hangs. A release that fails or does not
// answer is reported without its text, which can repeat the lock's owner, and leaves the lock
// to expire.
func (l *lease) release(ctx context.Context, out *console.Console) {
	err := l.releaseLock(ctx)
	if err != nil {
		out.Warnf("The update lock was not released. It expires within %s.", updateLock)
	}
}

// releaseLock asks the store to free this owner's lock, and returns an error when the store
// fails, does not answer in time or panics. The framework's own release strips the context of
// its deadline, so the store is called directly, with a fresh deadline: a release must not
// depend on whether the command's context was canceled on the way out.
func (l *lease) releaseLock(ctx context.Context) error {
	c, prefix, err := oneStore(context.WithoutCancel(ctx), l.store)
	if err != nil {
		return err
	}
	ctx, cancel := cacheContext(context.WithoutCancel(ctx))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		defer func() {
			// A store's panic is not let out: its text can repeat a lock's owner.
			if failed := recover(); failed != nil {
				done <- errors.New("the store panicked")
			}
		}()
		_, err := c.Store().ReleaseLock(ctx, prefix+updateLockName, l.lock.Owner())
		done <- err
	}()
	select {
	case err = <-done:
		return err
	case <-time.After(cacheTimeout):
		return errors.New("the store did not answer")
	}
}

// storeProblem names why an operation on the cache store failed, without the store's text,
// which can repeat its configuration or a lock's owner.
func storeProblem(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "The cache store did not answer in time."
	case errors.Is(err, context.Canceled):
		return "The operation was canceled."
	}
	return "The cache store did not answer."
}

// Run fetches the sources and saves the merged list, with the output of PHP's command. Over a
// shared cache the update holds a lock on the cache store the list is published to, renewed
// while it runs. An update that cannot show it holds the lock saves nothing; one that finds it
// lost, or cannot find it held, after the save removes the cached list and loads the storage
// file again, so every process reads the latest save.
func (c *updateCommand) Run(ctx context.Context, out *console.Console) error {
	if !c.shared {
		return c.update(ctx, out, nil)
	}
	// A store that cannot hold the list is refused before anything is fetched.
	resolved, _, err := oneStore(ctx, c.store)
	if err != nil {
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
		out.Errorf("Could not lock the update: %s", storeProblem(err))
		return console.Exit(1)
	}
	if !acquired {
		out.Error("Another disposable:update is already running.")
		return console.Exit(1)
	}
	// The lock is released when the command ends, however it ends.
	defer current.release(ctx, out)
	if !keepsLocks(resolved) {
		// The discard store acquires every lock and owns none: nothing to renew or to lose.
		out.Verbose("The cache store keeps no lock: this update runs without one.")
		return c.update(ctx, out, nil)
	}
	stop := current.renew(ctx)
	defer stop()
	return c.update(ctx, out, current)
}

// keepsLocks reports whether the store keeps locks. The discard store does not.
func keepsLocks(c *cache.Cache) bool {
	switch c.Store().(type) {
	case cache.DiscardStore, *cache.DiscardStore:
		return false
	}
	return true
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
		out.Errorf("The update lock could not be checked. %s Nothing was saved.", storeProblem(err))
		return console.Exit(1)
	}
	if !held {
		out.Error("The lock on the update was lost: another update may be running. Nothing was saved.")
		return console.Exit(1)
	}
	out.Line("Saving response to storage...")
	saved := c.domains.SaveToStorage(ctx, entries)
	if saved != nil && !errors.Is(saved, disposable.ErrCacheWrite) {
		out.Errorf("Could not write to storage (%s)! %v", c.domains.StoragePath(), saved)
		return console.Exit(1)
	}
	// The lock can change hands while the save runs, and the check before it does not cover
	// that. An update that cannot show it still holds the lock treats its publication as
	// failed: the cache may hold a list older than the file, also when the cache write failed
	// after it stored the list.
	held, cause := current.held(ctx)
	if cause != nil || !held {
		return c.unpublished(ctx, out, cause)
	}
	if saved != nil {
		out.Errorf("The list is saved in %s, but the cache was not updated: %s", c.domains.StoragePath(), storeProblem(saved))
		return console.Exit(1)
	}
	out.Success("Disposable domains list updated successfully.")
	out.Verbosef("Saved %d domains to %s.", len(entries), c.domains.StoragePath())
	return nil
}

// unpublished undoes what it can after a save whose lock was lost or could not be checked: the
// cached list is removed, so the next check in every process reads the storage file, and the
// list in use here is loaded again from that file, without reading the cache.
func (c *updateCommand) unpublished(ctx context.Context, out *console.Console, cause error) error {
	if cause != nil {
		out.Errorf("The update lock could not be checked after the save. %s Another update may have run.", storeProblem(cause))
	} else {
		out.Error("The lock on the update was lost while it saved: another update may have run.")
	}
	if forgotten := c.domains.FlushCache(ctx); forgotten != nil {
		out.Errorf("The cached list could not be removed. %s Run the update again, from one scheduler.", storeProblem(forgotten))
	} else {
		if err := c.domains.ReloadFromStorage(ctx); err != nil {
			out.Errorf("The list in use could not be loaded again. %s Run the update again, from one scheduler.", storeProblem(err))
		}
		out.Error("The cached list was removed, so the next check reads the storage file. Run updates from one scheduler.")
	}
	return console.Exit(1)
}
