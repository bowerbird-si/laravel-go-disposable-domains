package laraveldisposable

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/console"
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

// storePackage registers a cache store under a name.
type storePackage struct {
	name  string
	store cache.Store
}

func (p storePackage) Register(app *laravel.Registrar) error {
	app.CacheStore(p.name, p.store)
	return nil
}

// updateApp builds an application that publishes its list to the named store.
func updateApp(t *testing.T, store cache.Store) (*laravel.App, context.Context) {
	t.Helper()
	base := t.TempDir()
	cfg := laraveltest.Config()
	cfg.App.BasePath = base
	app, err := laravel.New(laravel.Options{
		Config: cfg,
		Env: config.NewEnv(map[string]string{
			"DISPOSABLE_CACHE_STORE": "lists",
			"DISPOSABLE_STORAGE":     filepath.Join(base, "domains.json"),
			"DISPOSABLE_SOURCES":     listServer(t).URL,
		}),
		Packages: []laravel.Package{storePackage{name: "lists", store: store}, &Package{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	return app, app.Context(context.Background())
}

// runUpdate runs one disposable:update in the application of ctx.
func runUpdate(ctx context.Context, app *laravel.App) (string, error) {
	var out strings.Builder
	err := app.Call(ctx, console.New(nil, &out, &out), "disposable:update")
	return out.String(), err
}

// listServer serves a valid list.
func listServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`["fresh.example"]`))
	}))
	t.Cleanup(server.Close)
	return server
}

// slowReleaseStore frees the lock and answers only after a while. It hands on the context it
// was given.
type slowReleaseStore struct {
	cache.Store
	delay time.Duration
	seen  chan context.Context
}

func (s *slowReleaseStore) ReleaseLock(ctx context.Context, name, owner string) (bool, error) {
	s.seen <- ctx
	ok, err := s.Store.ReleaseLock(ctx, name, owner)
	time.Sleep(s.delay)
	return ok, err
}

// hungReleaseStore never answers a release until told to.
type hungReleaseStore struct {
	cache.Store
	answer chan struct{}
}

func (s *hungReleaseStore) ReleaseLock(context.Context, string, string) (bool, error) {
	<-s.answer
	return false, nil
}

// panickingReleaseStore panics in its release, with a text that repeats what it was given.
type panickingReleaseStore struct{ cache.Store }

func (s *panickingReleaseStore) ReleaseLock(_ context.Context, _, owner string) (bool, error) {
	panic("release failed for " + owner + ": S3CRET-store")
}

// A store that panics during the release does not take the command down, and the panic's text
// is not printed.
func TestCommandSurvivesAPanickingRelease(t *testing.T) {
	store := &panickingReleaseStore{Store: cache.NewMemoryStore()}
	app, ctx := updateApp(t, store)
	out, err := runUpdate(ctx, app)
	if err != nil {
		t.Fatalf("disposable:update: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Disposable domains list updated successfully.") || !strings.Contains(out, "update lock was not released") {
		t.Errorf("the output lacks the success line or the warning: %s", out)
	}
	if strings.Contains(out, "S3CRET-store") {
		t.Errorf("the output repeats the store's text: %s", out)
	}
}

type deadlineReleaseStore struct{ cache.Store }

func (s deadlineReleaseStore) ReleaseLock(ctx context.Context, name, owner string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if deadline, ok := ctx.Deadline(); !ok || !time.Now().Before(deadline) {
		return false, errors.New("release requires a live deadline")
	}
	return s.Store.ReleaseLock(ctx, name, owner)
}

// The release does not depend on the command's context: one that was canceled on the way out
// still leaves the lock free.
func TestReleaseIgnoresACanceledContext(t *testing.T) {
	store := deadlineReleaseStore{Store: cache.NewMemoryStore()}
	_, parent := updateApp(t, store)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	client, _, err := oneStore(ctx, "lists")
	if err != nil {
		t.Fatal(err)
	}
	current := &lease{lock: client.Lock(updateLockName, updateLock), store: "lists"}
	if ok, err := current.call(ctx, current.lock.Acquire); !ok || err != nil {
		t.Fatalf("acquiring the lock: %v", err)
	}
	var out strings.Builder
	cancel()
	current.release(ctx, console.New(nil, &out, &out))
	if out.Len() != 0 {
		t.Errorf("the release of a live lock warned: %s", out.String())
	}
	fresh := context.WithoutCancel(ctx)
	if locked, err := client.Lock(updateLockName, time.Minute).IsLocked(fresh); err != nil || locked {
		t.Fatalf("the lock is still held after a release under a canceled context: locked %v, %v", locked, err)
	}
}

// Renewal stops before the lock is released. A renewal that ran after the release would take the
// lock again and leave it held when the command has ended.
func TestCommandEndsWithTheLockReleased(t *testing.T) {
	shortenLock(t, 60*time.Millisecond, 5*time.Millisecond)
	store := &slowReleaseStore{Store: cache.NewMemoryStore(), delay: 150 * time.Millisecond, seen: make(chan context.Context, 1)}
	app, ctx := updateApp(t, store)
	out, err := runUpdate(ctx, app)
	if err != nil {
		t.Fatalf("disposable:update: %v\n%s", err, out)
	}
	if locked, err := cache.Use("lists").Lock(updateLockName, time.Minute).IsLocked(ctx); err != nil || locked {
		t.Fatalf("the lock is still held after the command: locked %v, %v", locked, err)
	}
	// The store's release got a context that ends, so a store that honours it cannot hang.
	if given := <-store.seen; given.Done() == nil {
		t.Fatal("the release reached the store without a deadline")
	} else if _, ok := given.Deadline(); !ok {
		t.Fatal("the release reached the store without a deadline")
	}
}

// The framework's release has no deadline. The command waits for it for a bounded time, then
// ends with a warning and the update's outcome.
func TestCommandEndsWhenTheReleaseNeverAnswers(t *testing.T) {
	store := &hungReleaseStore{Store: cache.NewMemoryStore(), answer: make(chan struct{})}
	defer close(store.answer)
	app, ctx := updateApp(t, store)
	done := make(chan string, 1)
	go func() {
		out, err := runUpdate(ctx, app)
		if err != nil {
			out += "\nerror: " + err.Error()
		}
		done <- out
	}()
	select {
	case out := <-done:
		if !strings.Contains(out, "Disposable domains list updated successfully.") || !strings.Contains(out, "update lock was not released") {
			t.Errorf("the output lacks the success line or the warning: %s", out)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not end while the release hung")
	}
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

// A store that cannot be resolved is an error that names it, not the framework's panic.
func TestLeaseReportsAnUnknownStore(t *testing.T) {
	ctx := lockContext(t)
	current := &lease{store: "no-such-store", lock: cache.Use("no-such-store").Lock(updateLockName, time.Minute)}
	ok, err := current.call(ctx, current.lock.Acquire)
	if ok || err == nil || err.Error() != `laraveldisposable: cannot resolve the cache store "no-such-store"` {
		t.Fatalf("acquiring on an unknown store = %v, %v, want an error that names the store", ok, err)
	}
}

// The text of a panic over a store is not repeated: it can hold the store's configuration.
func TestStoreErrorsNameTheStoreOnly(t *testing.T) {
	ctx := lockContext(t)
	current := &lease{store: "lists", lock: (&cache.Cache{}).Lock(updateLockName, time.Minute)}
	_, err := current.call(ctx, func(context.Context) (bool, error) { panic("S3CRET-marker") })
	if err == nil || strings.Contains(err.Error(), "S3CRET-marker") || err.Error() != `laraveldisposable: cannot resolve the cache store "lists"` {
		t.Fatalf("call = %v, want an error that names the store and nothing else", err)
	}
	if _, _, err := oneStore(ctx, "no-such-store"); err == nil || err.Error() != `laraveldisposable: cannot resolve the cache store "no-such-store"` {
		t.Fatalf("oneStore = %v, want an error that names the store and nothing else", err)
	}
}

// A nil lease is always held: a local update has no lock to lose.
func TestNilLeaseIsHeld(t *testing.T) {
	var current *lease
	if held, err := current.held(context.Background()); err != nil || !held {
		t.Fatalf("a nil lease is not held: %v, %v", held, err)
	}
}
