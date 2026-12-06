package laraveldisposable_test

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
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
}

func (s *lockStore) ReleaseLock(ctx context.Context, name, owner string) (bool, error) {
	if s.releaseFails.Load() {
		return false, errors.New("lock backend is away")
	}
	return s.Store.ReleaseLock(ctx, name, owner)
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
		case len(emailMessages) > 0 && !slices.Equal(messages, emailMessages):
			t.Errorf("the rule answered %q for an address the email rule refuses, want that rule's %q", messages, emailMessages)
		case len(emailMessages) == 0 && len(email) <= disposable.MaxEmailBytes:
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
