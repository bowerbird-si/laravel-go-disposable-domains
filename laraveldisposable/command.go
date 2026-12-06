package laraveldisposable

import (
	"context"
	"errors"
	"time"

	"go.laravel.com/cache"
	"go.laravel.com/console"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// updateLock bounds how long a running disposable:update holds the lock that stops a second
// one over the same cache.
const updateLock = 10 * time.Minute

// updateCommand is disposable:update. Register installs it; the command holds the service it
// was built with, so the list it saves is the list the application checks with.
type updateCommand struct {
	domains *disposable.Domains
	shared  bool // the list is published to a cache other processes read
}

func (*updateCommand) Name() string { return "disposable:update" }

func (*updateCommand) Description() string {
	return "Updates to the latest disposable email domains list"
}

// Run fetches the sources and saves the merged list, with the output of PHP's command. Over a
// shared cache it holds a lock, so two updates cannot publish their lists in opposite orders.
func (c *updateCommand) Run(ctx context.Context, out *console.Console) error {
	if !c.shared {
		return c.update(ctx, out)
	}
	ran, err := cache.Lock("disposable-domains:update", updateLock).Run(ctx, func(ctx context.Context) error {
		return c.update(ctx, out)
	})
	if ran {
		return err // The update's own outcome, already printed.
	}
	if err != nil {
		out.Errorf("Could not lock the update: %v", err)
		return console.Exit(1)
	}
	out.Error("Another disposable:update is already running.")
	return console.Exit(1)
}

// update is the command's work.
func (c *updateCommand) update(ctx context.Context, out *console.Console) error {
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
