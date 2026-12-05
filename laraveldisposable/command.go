package laraveldisposable

import (
	"context"
	"errors"

	"go.laravel.com/console"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// updateCommand is disposable:update. Register installs it; the command holds the service it
// was built with, so the list it saves is the list the application checks with.
type updateCommand struct {
	domains *disposable.Domains
}

func (*updateCommand) Name() string { return "disposable:update" }

func (*updateCommand) Description() string {
	return "Updates to the latest disposable email domains list"
}

// Run fetches the sources and saves the merged list, with the output of PHP's command.
func (c *updateCommand) Run(ctx context.Context, out *console.Console) error {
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
