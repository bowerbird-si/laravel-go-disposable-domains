package laraveldisposable_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
	"github.com/bowerbird-si/laravel-go-disposable-domains/laraveldisposable"
)

// updateLock is the name disposable:update locks on its cache store.
const updateLock = "disposable-domains:update"

// lockStore is an in-memory cache store whose lock release fails on request.
type lockStore struct {
	cache.Store
	releaseFails atomic.Bool
	owner        atomic.Value // the owner of the release that failed
}

func (s *lockStore) ReleaseLock(ctx context.Context, name, owner string) (bool, error) {
	if s.releaseFails.Load() {
		s.owner.Store(owner)
		return false, fmt.Errorf("release failed for %s", owner)
	}
	return s.Store.ReleaseLock(ctx, name, owner)
}

// mergedVars returns a copy of base with extra on top.
func mergedVars(base, extra map[string]string) map[string]string {
	merged := maps.Clone(base)
	maps.Copy(merged, extra)
	return merged
}

// namedApp builds an application that publishes its list to the named in-memory store.
func namedApp(t testing.TB, store cache.Store, vars map[string]string) (*laravel.App, string) {
	t.Helper()
	base := t.TempDir()
	cfg := laraveltest.Config()
	cfg.App.BasePath = base
	vars = maps.Clone(vars)
	vars["DISPOSABLE_CACHE_STORE"] = "lists"
	app, err := laravel.New(laravel.Options{
		Config:   cfg,
		Env:      config.NewEnv(vars),
		Packages: []laravel.Package{namedStorePackage{name: "lists", store: store}, laraveldisposable.New()},
	})
	if err != nil {
		t.Fatalf("laravel.New: %v", err)
	}
	t.Cleanup(func() { app.Close() })
	return app, base
}

// configuredApp is buildApp with changes to the application's own configuration, such as its
// default cache store.
func configuredApp(t testing.TB, vars map[string]string, change func(cfg *config.Config)) (*laravel.App, string) {
	t.Helper()
	base := t.TempDir()
	cfg := laraveltest.Config()
	cfg.App.BasePath = base
	change(cfg)
	app, err := laravel.New(laravel.Options{
		Config:   cfg,
		Env:      config.NewEnv(vars),
		Packages: []laravel.Package{laraveldisposable.New()},
	})
	if err != nil {
		t.Fatalf("laravel.New: %v", err)
	}
	t.Cleanup(func() { app.Close() })
	return app, base
}

// The lock is taken on the cache store the list is published to. Two applications that share
// a named store do not update at once, although the default store of each is its own; and a
// lock on the default store does not stop an update over the named store.
func TestUpdateCommandLocksTheSelectedStore(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	store := cache.NewMemoryStore()
	first, _ := namedApp(t, store, map[string]string{"DISPOSABLE_SOURCES": server.URL})
	second, _ := namedApp(t, store, map[string]string{"DISPOSABLE_SOURCES": server.URL})

	// A lock on the first application's default store, as another command on it would hold one.
	ctx := scoped(first)
	defaultLock := cache.Lock(updateLock, time.Minute)
	if ok, err := defaultLock.Acquire(ctx); err != nil || !ok {
		t.Fatalf("acquiring the default store's lock: %v", err)
	}
	if output, code := runCommand(t, first, "disposable:update"); code != 0 {
		t.Fatalf("disposable:update exited %d while only the default store was locked: %s", code, output)
	}
	defaultLock.Release(ctx)

	// A lock on the shared store, held from the other application.
	other := scoped(second)
	running := cache.Use("lists").Lock(updateLock, time.Minute)
	if ok, err := running.Acquire(other); err != nil || !ok {
		t.Fatalf("acquiring the named store's lock: %v", err)
	}
	if output, code := runCommand(t, first, "disposable:update"); code != 1 || !strings.Contains(output, "Another disposable:update is already running.") {
		t.Fatalf("disposable:update exited %d while the named store was locked: %s", code, output)
	}
	running.Release(other)
	if output, code := runCommand(t, first, "disposable:update"); code != 0 {
		t.Fatalf("disposable:update exited %d once the lock was free: %s", code, output)
	}
}

// An update that loses the lock while it fetches does not save: another update may be
// publishing its own list. The stored list stays as it was.
func TestUpdateCommandStopsWhenItLosesTheLock(t *testing.T) {
	fetching := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetching <- struct{}{}
		<-release
		_, _ = w.Write([]byte(`["fresh.example"]`))
	}))
	t.Cleanup(server.Close)
	app, base := newApp(t, map[string]string{"DISPOSABLE_SOURCES": server.URL})
	path := storageFile(t, base, `["keep.example"]`)
	type outcome struct {
		output string
		code   int
	}
	done := make(chan outcome, 1)
	go func() {
		output, code := runCommand(t, app, "disposable:update")
		done <- outcome{output: output, code: code}
	}()
	select {
	case <-fetching:
	case <-time.After(5 * time.Second):
		t.Fatal("the command never fetched")
	}
	// Another process takes the lock.
	ctx := scoped(app)
	other := cache.Lock(updateLock, time.Minute)
	if err := other.ForceRelease(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := other.Acquire(ctx); err != nil || !ok {
		t.Fatalf("taking the lock as another owner: %v", err)
	}
	close(release)
	got := <-done
	if got.code != 1 || !strings.Contains(got.output, "The lock on the update was lost") {
		t.Fatalf("disposable:update exited %d: %s", got.code, got.output)
	}
	if strings.Contains(got.output, successLine) {
		t.Errorf("the command reports success without the lock: %s", got.output)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `["keep.example"]` {
		t.Errorf("the storage file holds %s (%v), want the previous list", data, err)
	}
	other.Release(ctx)
	if output, code := runCommand(t, app, "disposable:update"); code != 0 {
		t.Fatalf("disposable:update exited %d once the lock was free: %s", code, output)
	}
}

// The lock is released after the command's output. A release that fails changes nothing in
// the outcome: the list is saved, the command succeeds, and a warning says the lock expires.
func TestUpdateCommandSurvivesAFailedRelease(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	store := &lockStore{Store: cache.NewMemoryStore()}
	store.releaseFails.Store(true)
	app, _ := namedApp(t, store, map[string]string{"DISPOSABLE_SOURCES": server.URL})
	output, code := runCommand(t, app, "disposable:update")
	if code != 0 {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	if !strings.Contains(output, successLine) || !strings.Contains(output, "update lock was not released") {
		t.Errorf("the output lacks the success line or the warning: %s", output)
	}
	// The release's text can repeat the lock's owner: none of it is printed.
	if owner, _ := store.owner.Load().(string); owner == "" || strings.Contains(output, owner) {
		t.Errorf("the output repeats the lock's owner %q: %s", owner, output)
	}
	if !laraveldisposable.From(scoped(app)).IsDisposable(scoped(app), "x@fresh.example") {
		t.Error("the list is not in use")
	}
}

// The rule takes whatever a form submits. For any value, the verdict is the email rule's where
// that rule fails, and otherwise the check over the address: a value that is not an address
// passes, as in PHP, and one over MaxEmailBytes fails with the email rule's message.
func FuzzIndisposableRule(f *testing.F) {
	for _, seed := range []string{
		"user@example.com", "user@yopmail.com", "", "   ", "plainaddress", "user@İ.example",
		"user@yopmail。com", "a@b@c", "x@\x00", strings.Repeat(" ", 5000),
		strings.Repeat("a", 5000) + "@yopmail.com", strings.Repeat("a", disposable.MaxEmailBytes) + "@yopmail.com",
	} {
		f.Add(seed)
	}
	app, _ := newApp(f, map[string]string{"DISPOSABLE_CACHE_ENABLED": "false"})
	f.Fuzz(func(t *testing.T, email string) {
		ctx := scoped(app)
		form := &signupForm{Email: email}
		errs, err := validation.Validate(ctx, form, rule.Field(&form.Email, laraveldisposable.Indisposable{}))
		if err != nil {
			t.Fatalf("Validate: %v", err)
		}
		emailErrs, err := validation.Validate(ctx, form, rule.Field(&form.Email, rule.Email))
		if err != nil {
			t.Fatalf("Validate with the email rule: %v", err)
		}
		messages, emailMessages := errs.Messages("email"), emailErrs.Messages("email")
		switch {
		case len(email) > disposable.MaxEmailBytes && strings.TrimSpace(email) == "":
			if len(messages) != 0 {
				t.Fatalf("an oversized blank value returned %q; want no failures", messages)
			}
		case len(email) > disposable.MaxEmailBytes:
			if !slices.Equal(messages, []string{emailMessage}) {
				t.Fatalf("an oversized value returned %q; want the email failure", messages)
			}
		case len(emailMessages) > 0 && !slices.Equal(messages, emailMessages):
			t.Errorf("the rule answered %q for an address the email rule refuses, want that rule's %q", messages, emailMessages)
		case len(emailMessages) == 0:
			disposed := laraveldisposable.From(ctx).IsDisposable(ctx, email)
			if disposed && !slices.Equal(messages, []string{disposableMessage}) {
				t.Errorf("the rule answered %q for a disposable address, want %q", messages, disposableMessage)
			}
			if !disposed && len(messages) != 0 {
				t.Errorf("the rule answered %q for an address that is not disposable", messages)
			}
		}
	})
}

// pausingStore is an in-memory store whose first Put waits until it is released.
type pausingStore struct {
	cache.Store
	entered      chan struct{} // closed when the first Put has started
	release      chan struct{} // closed to let the first Put return
	calls        atomic.Int32
	failAfterPut atomic.Bool // the first Put stores the list and then reports a failure
	getFails     atomic.Bool // every read fails
}

func (s *pausingStore) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if s.calls.Add(1) == 1 {
		close(s.entered)
		<-s.release
		if s.failAfterPut.Load() {
			_ = s.Store.Put(ctx, key, value, ttl)
			return errors.New("the write's outcome is not known")
		}
	}
	return s.Store.Put(ctx, key, value, ttl)
}

func (s *pausingStore) Get(ctx context.Context, key string) ([]byte, error) {
	if s.getFails.Load() {
		return nil, errors.New("the cache is away")
	}
	return s.Store.Get(ctx, key)
}

// An update that loses the lock while it saves, after the check before the save, does not leave
// its list in the cache over a newer save: the cached list is removed, so the next check reads
// the storage file, which holds the latest save. The lock itself does not order the two saves.
func TestUpdateCommandLosesTheLockWhileItSaves(t *testing.T) {
	store := &pausingStore{Store: cache.NewMemoryStore(), entered: make(chan struct{}), release: make(chan struct{})}
	path := filepath.Join(t.TempDir(), "domains.json")
	if err := os.WriteFile(path, []byte(`["keep.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	firstList, secondList := listServer(t, `["first.example"]`), listServer(t, `["second.example"]`)
	shared := map[string]string{"DISPOSABLE_STORAGE": path}
	first, _ := namedApp(t, store, mergedVars(shared, map[string]string{"DISPOSABLE_SOURCES": firstList.URL}))
	second, _ := namedApp(t, store, mergedVars(shared, map[string]string{"DISPOSABLE_SOURCES": secondList.URL}))

	type outcome struct {
		output string
		code   int
	}
	done := make(chan outcome, 1)
	go func() {
		output, code := runCommand(t, first, "disposable:update")
		done <- outcome{output: output, code: code}
	}()
	select {
	case <-store.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first update never reached the cache")
	}

	// Another process takes the lock and frees it again, and its update runs to the end.
	ctx := scoped(second)
	other := cache.Use("lists").Lock(updateLock, time.Minute)
	if err := other.ForceRelease(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := other.Acquire(ctx); err != nil || !ok {
		t.Fatalf("taking the lock as another owner: %v", err)
	}
	if _, err := other.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if output, code := runCommand(t, second, "disposable:update"); code != 0 {
		t.Fatalf("the second update exited %d: %s", code, output)
	}

	close(store.release)
	got := <-done
	if got.code != 1 || !strings.Contains(got.output, "lost while it saved") || strings.Contains(got.output, successLine) {
		t.Fatalf("the first update exited %d: %s", got.code, got.output)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `["second.example"]` {
		t.Errorf("the storage file holds %s (%v), want the newer save", data, err)
	}
	prefix := config.From(ctx).Cache.Prefix
	if raw, err := cache.Use("lists").Resolve(ctx).Store().Get(ctx, prefix+disposable.DefaultCacheKey); err != nil || raw != nil {
		t.Errorf("the cache holds %q (%v), want nothing: it may hold a list older than the file", raw, err)
	}
	// The losing service reads the storage file again: it no longer answers with its own list.
	ctxFirst := scoped(first)
	if laraveldisposable.From(ctxFirst).IsDisposable(ctxFirst, "x@first.example") || !laraveldisposable.From(ctxFirst).IsDisposable(ctxFirst, "x@second.example") {
		t.Error("the losing update's service still uses its own list")
	}
}

// The discard store acquires a lock and never owns it. The update runs without one and saves
// the list: the store keeps nothing, so there is nothing to order.
func TestUpdateCommandOnTheDiscardStore(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	app, base := configuredApp(t, map[string]string{"DISPOSABLE_SOURCES": server.URL}, func(cfg *config.Config) { cfg.Cache.Store = "discard" })
	output, code := runCommand(t, app, "disposable:update")
	if code != 0 || !strings.Contains(output, successLine) {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	if data, err := os.ReadFile(filepath.Join(base, "storage", "framework", "disposable_domains.json")); err != nil || string(data) != `["fresh.example"]` {
		t.Errorf("the storage file holds %s (%v), want the saved list", data, err)
	}
}

// A failover store cannot hold the list: the update refuses it before fetching anything, and a
// check reports it and reads the storage file.
func TestFailoverStoreIsRefused(t *testing.T) {
	vars := map[string]string{"DISPOSABLE_SOURCES": listServer(t, `["fresh.example"]`).URL}
	app, base := configuredApp(t, vars, func(cfg *config.Config) {
		cfg.Cache.Store = "failover"
		cfg.Cache.FailoverStores = []string{"memory", "discard"}
	})
	path := storageFile(t, base, `["keep.example"]`)
	output, code := runCommand(t, app, "disposable:update")
	if code != 1 || !strings.Contains(output, "failover store") || strings.Contains(output, successLine) {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `["keep.example"]` {
		t.Errorf("the storage file holds %s (%v), want the previous list", data, err)
	}
	ctx := scoped(app)
	if !laraveldisposable.From(ctx).IsDisposable(ctx, "x@keep.example") {
		t.Error("the storage file is not read when the cache is refused")
	}
}

// The lock and the list share the store's namespace, so the key of the list cannot be the
// lock's name.
func TestReservedCacheKeyIsRefused(t *testing.T) {
	if _, _, err := buildApp(t, map[string]string{"DISPOSABLE_CACHE_KEY": updateLock}); err == nil || !strings.Contains(err.Error(), "reserved for the update lock") {
		t.Fatalf("an application with the lock's name as cache key starts with %v, want an error", err)
	}
}

// handedOverStore is an in-memory store that hands every lock it acquires over to another
// owner at once.
type handedOverStore struct{ cache.Store }

func (s *handedOverStore) AcquireLock(ctx context.Context, name, owner string, ttl time.Duration) (bool, error) {
	if ok, err := s.Store.AcquireLock(ctx, name, owner, ttl); err != nil || !ok {
		return ok, err
	}
	if _, err := s.Store.ReleaseLock(ctx, name, owner); err != nil {
		return false, err
	}
	_, err := s.Store.AcquireLock(ctx, name, "another-owner", ttl)
	return true, err
}

// ownerErrorsStore fails the next owner read each time failNext is set.
type ownerErrorsStore struct {
	cache.Store
	failNext atomic.Bool
}

func (s *ownerErrorsStore) LockOwner(ctx context.Context, name string) (string, error) {
	if s.failNext.Swap(false) {
		return "", errors.New("lock backend is away")
	}
	return s.Store.LockOwner(ctx, name)
}

// A lock that another owner holds right after it was acquired is a lost lock, not a store
// without locks: the update saves nothing.
func TestUpdateCommandSavesNothingWhenOwnershipMoved(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	app, base := namedApp(t, &handedOverStore{Store: cache.NewMemoryStore()}, map[string]string{"DISPOSABLE_SOURCES": server.URL})
	path := storageFile(t, base, `["keep.example"]`)
	output, code := runCommand(t, app, "disposable:update")
	if code != 1 || !strings.Contains(output, "Nothing was saved") || strings.Contains(output, successLine) {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `["keep.example"]` {
		t.Errorf("the storage file holds %s (%v), want the previous list", data, err)
	}
}

// An owner read that fails before the save saves nothing, and the lock is released after all.
func TestUpdateCommandReleasesTheLockWhenTheOwnerReadFails(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	store := &ownerErrorsStore{Store: cache.NewMemoryStore()}
	app, base := namedApp(t, store, map[string]string{"DISPOSABLE_SOURCES": server.URL})
	path := storageFile(t, base, `["keep.example"]`)
	store.failNext.Store(true)
	output, code := runCommand(t, app, "disposable:update")
	if code != 1 || !strings.Contains(output, "could not be checked") || strings.Contains(output, successLine) {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `["keep.example"]` {
		t.Errorf("the storage file holds %s (%v), want the previous list", data, err)
	}
	if ok, err := cache.Use("lists").Lock(updateLock, time.Minute).Acquire(scoped(app)); err != nil || !ok {
		t.Fatalf("the lock is still held after the command: %v", err)
	}
}

// An owner read that fails after the save is a publication that cannot be shown to be held: the
// cached list is removed and the service reads the storage file again, as after a lost lock.
func TestUpdateCommandTreatsAFailedOwnerReadAfterTheSaveAsLost(t *testing.T) {
	pausing := &pausingStore{Store: cache.NewMemoryStore(), entered: make(chan struct{}), release: make(chan struct{})}
	store := &ownerErrorsStore{Store: pausing}
	path := filepath.Join(t.TempDir(), "domains.json")
	if err := os.WriteFile(path, []byte(`["keep.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	firstList, secondList := listServer(t, `["first.example"]`), listServer(t, `["second.example"]`)
	shared := map[string]string{"DISPOSABLE_STORAGE": path}
	first, _ := namedApp(t, store, mergedVars(shared, map[string]string{"DISPOSABLE_SOURCES": firstList.URL}))
	second, _ := namedApp(t, store, mergedVars(shared, map[string]string{"DISPOSABLE_SOURCES": secondList.URL}))
	type outcome struct {
		output string
		code   int
	}
	done := make(chan outcome, 1)
	go func() {
		output, code := runCommand(t, first, "disposable:update")
		done <- outcome{output: output, code: code}
	}()
	select {
	case <-pausing.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first update never reached the cache")
	}
	// Another process takes the lock and frees it again, so the second update can run.
	ctxSecond := scoped(second)
	other := cache.Use("lists").Lock(updateLock, time.Minute)
	if err := other.ForceRelease(ctxSecond); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Release(ctxSecond); err != nil {
		t.Fatal(err)
	}
	if output, code := runCommand(t, second, "disposable:update"); code != 0 {
		t.Fatalf("the second update exited %d: %s", code, output)
	}
	// From here the first update's owner reads fail.
	store.failNext.Store(true)
	close(pausing.release)
	got := <-done
	if got.code != 1 || !strings.Contains(got.output, "could not be checked after the save") || strings.Contains(got.output, successLine) {
		t.Fatalf("the first update exited %d: %s", got.code, got.output)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != `["second.example"]` {
		t.Errorf("the storage file holds %s (%v), want the newer save", data, err)
	}
	ctx := scoped(first)
	prefix := config.From(ctx).Cache.Prefix
	if raw, err := cache.Use("lists").Resolve(ctx).Store().Get(ctx, prefix+disposable.DefaultCacheKey); err != nil || raw != nil {
		t.Errorf("the cache holds %q (%v), want nothing", raw, err)
	}
	if laraveldisposable.From(ctx).IsDisposable(ctx, "x@first.example") || !laraveldisposable.From(ctx).IsDisposable(ctx, "x@second.example") {
		t.Error("the first update's service does not read the storage file again")
	}
}

// overlap runs two updates over one store and one storage file: the first pauses inside its
// cache write, the lock is handed over and the second runs to the end while before runs, then
// the first is released. It returns the first application and the first update's outcome.
func overlap(t *testing.T, store cache.Store, pause *pausingStore, before func(second *laravel.App)) (*laravel.App, string, int) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "domains.json")
	if err := os.WriteFile(path, []byte(`["keep.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	firstList, secondList := listServer(t, `["first.example"]`), listServer(t, `["second.example"]`)
	shared := map[string]string{"DISPOSABLE_STORAGE": path}
	first, _ := namedApp(t, store, mergedVars(shared, map[string]string{"DISPOSABLE_SOURCES": firstList.URL}))
	second, _ := namedApp(t, store, mergedVars(shared, map[string]string{"DISPOSABLE_SOURCES": secondList.URL}))
	done := make(chan struct {
		output string
		code   int
	}, 1)
	go func() {
		output, code := runCommand(t, first, "disposable:update")
		done <- struct {
			output string
			code   int
		}{output, code}
	}()
	select {
	case <-pause.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first update never reached the cache")
	}
	// Another process takes the lock and frees it again, so the second update can run.
	ctxSecond := scoped(second)
	other := cache.Use("lists").Lock(updateLock, time.Minute)
	if err := other.ForceRelease(ctxSecond); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Release(ctxSecond); err != nil {
		t.Fatal(err)
	}
	if output, code := runCommand(t, second, "disposable:update"); code != 0 {
		t.Fatalf("the second update exited %d: %s", code, output)
	}
	if before != nil {
		before(second)
	}
	close(pause.release)
	got := <-done
	return first, got.output, got.code
}

// storedList reads what memory holds under the cache key, without going through the store the
// service was given.
func storedList(t *testing.T, ctx context.Context, memory cache.Store) []byte {
	t.Helper()
	raw, err := memory.Get(ctx, config.From(ctx).Cache.Prefix+disposable.DefaultCacheKey)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A cache write that stored the list and then reported a failure is a publication like any
// other: an update that has lost its lock by then removes the cached list and reads the storage
// file again.
func TestUpdateCommandRemovesACachedListWhoseWriteReportedAFailure(t *testing.T) {
	memory := cache.NewMemoryStore()
	pause := &pausingStore{Store: memory, entered: make(chan struct{}), release: make(chan struct{})}
	pause.failAfterPut.Store(true)
	first, output, code := overlap(t, pause, pause, nil)
	if code != 1 || !strings.Contains(output, "lost while it saved") || strings.Contains(output, successLine) {
		t.Fatalf("the first update exited %d: %s", code, output)
	}
	ctx := scoped(first)
	if raw := storedList(t, ctx, memory); raw != nil {
		t.Errorf("the cache holds %q, want nothing: it may hold a list older than the file", raw)
	}
	if laraveldisposable.From(ctx).IsDisposable(ctx, "x@first.example") || !laraveldisposable.From(ctx).IsDisposable(ctx, "x@second.example") {
		t.Error("the first update's service does not read the storage file again")
	}
}

// The recovery reads the storage file even while the cache cannot be read.
func TestUpdateCommandRecoversWhileTheCacheCannotBeRead(t *testing.T) {
	memory := cache.NewMemoryStore()
	pause := &pausingStore{Store: memory, entered: make(chan struct{}), release: make(chan struct{})}
	store := &ownerErrorsStore{Store: pause}
	first, output, code := overlap(t, store, pause, func(*laravel.App) {
		store.failNext.Store(true)
		pause.getFails.Store(true)
	})
	if code != 1 || !strings.Contains(output, "could not be checked after the save") || strings.Contains(output, successLine) {
		t.Fatalf("the first update exited %d: %s", code, output)
	}
	ctx := scoped(first)
	if raw := storedList(t, ctx, memory); raw != nil {
		t.Errorf("the cache holds %q, want nothing", raw)
	}
	if laraveldisposable.From(ctx).IsDisposable(ctx, "x@first.example") || !laraveldisposable.From(ctx).IsDisposable(ctx, "x@second.example") {
		t.Error("the first update's service does not read the storage file again")
	}
}

// loudStore is an in-memory store whose lock operations can fail with a diagnostic that repeats
// what they were given.
type loudStore struct {
	cache.Store
	failAcquire atomic.Bool
	failOwner   atomic.Bool
}

func (s *loudStore) AcquireLock(ctx context.Context, name, owner string, ttl time.Duration) (bool, error) {
	if s.failAcquire.Load() {
		return false, fmt.Errorf("acquiring %s for %s: S3CRET-store", name, owner)
	}
	return s.Store.AcquireLock(ctx, name, owner, ttl)
}

func (s *loudStore) LockOwner(ctx context.Context, name string) (string, error) {
	if s.failOwner.Load() {
		return "", fmt.Errorf("reading the owner of %s: S3CRET-store", name)
	}
	return s.Store.LockOwner(ctx, name)
}

// No text of a cache store's error reaches the console: it can repeat the store's configuration
// or a lock's owner.
func TestUpdateCommandPrintsNoStoreDiagnostics(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	for name, fail := range map[string]func(store *loudStore){
		"acquisition":    func(store *loudStore) { store.failAcquire.Store(true) },
		"the owner read": func(store *loudStore) { store.failOwner.Store(true) },
	} {
		store := &loudStore{Store: cache.NewMemoryStore()}
		fail(store)
		app, _ := namedApp(t, store, map[string]string{"DISPOSABLE_SOURCES": server.URL})
		output, code := runCommand(t, app, "disposable:update")
		if code != 1 {
			t.Errorf("%s: disposable:update exited %d: %s", name, code, output)
		}
		if strings.Contains(output, "S3CRET-store") {
			t.Errorf("%s: the output repeats the store's diagnostic: %s", name, output)
		}
		if !strings.Contains(output, "The cache store did not answer.") {
			t.Errorf("%s: the output does not name the problem: %s", name, output)
		}
	}
}
