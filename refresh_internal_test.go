package disposable

import (
	"context"
	"os"
	"testing"
	"time"
)

// clocked returns a Domains with a storage file and a clock the test moves.
func clocked(t *testing.T, interval time.Duration, entries ...string) (*Domains, *time.Time) {
	t.Helper()
	path := t.TempDir() + "/domains.json"
	data := []byte(`["` + entries[0] + `"]`)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := New(WithStoragePath(path), WithRefreshInterval(interval))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }
	return d, &now
}

func writeList(t *testing.T, d *Domains, domain string) {
	t.Helper()
	if err := os.WriteFile(d.storagePath, []byte(`["`+domain+`"]`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A loaded list is reused until the refresh interval has passed.
func TestRefreshInterval(t *testing.T) {
	ctx := context.Background()
	d, now := clocked(t, time.Minute, "first.example")
	if !d.IsDisposable(ctx, "x@first.example") {
		t.Fatal("the stored list is not in use")
	}
	writeList(t, d, "second.example")
	if d.IsDisposable(ctx, "x@second.example") {
		t.Fatal("the list reloaded before the interval passed")
	}
	*now = now.Add(59 * time.Second)
	if d.IsDisposable(ctx, "x@second.example") {
		t.Fatal("the list reloaded before the interval passed")
	}
	*now = now.Add(2 * time.Second)
	if !d.IsDisposable(ctx, "x@second.example") || d.IsDisposable(ctx, "x@first.example") {
		t.Fatal("the list did not reload once the interval passed")
	}

	// While another caller holds the load lock, a due refresh is skipped, not waited for.
	writeList(t, d, "third.example")
	*now = now.Add(2 * time.Minute)
	d.mu.Lock()
	if d.IsDisposable(ctx, "x@third.example") || !d.IsDisposable(ctx, "x@second.example") {
		t.Error("a caller that cannot take the lock did not keep the current list")
	}
	d.mu.Unlock()
	if !d.IsDisposable(ctx, "x@third.example") {
		t.Fatal("the list did not reload once the lock was free")
	}
}

// With no refresh interval the list loads once, until a write, a flush or Bootstrap.
func TestNoRefreshInterval(t *testing.T) {
	ctx := context.Background()
	d, now := clocked(t, 0, "first.example")
	d.IsDisposable(ctx, "x@first.example")
	writeList(t, d, "second.example")
	*now = now.Add(24 * time.Hour)
	if d.IsDisposable(ctx, "x@second.example") {
		t.Fatal("the list reloaded with no refresh interval")
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatal(err)
	}
	if d.IsDisposable(ctx, "x@first.example") || !d.IsDisposable(ctx, "x@yopmail.com") {
		t.Fatal("FlushStorage did not make the next check reload")
	}
}
