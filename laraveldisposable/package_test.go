package laraveldisposable_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/console"
	"go.laravel.com/laraveltest"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
	"github.com/bowerbird-si/laravel-go-disposable-domains/laraveldisposable"
)

// buildApp builds an application with the package, the given environment variables and a base
// path in a temporary directory. It returns the application and the base path.
func buildApp(t testing.TB, vars map[string]string, configure ...func(cfg *laraveldisposable.Config)) (*laravel.App, string, error) {
	t.Helper()
	base := t.TempDir()
	cfg := laraveltest.Config()
	cfg.App.BasePath = base
	app, err := laravel.New(laravel.Options{
		Config:   cfg,
		Env:      config.NewEnv(vars),
		Packages: []laravel.Package{laraveldisposable.New(configure...)},
	})
	if err == nil {
		t.Cleanup(func() { app.Close() })
	}
	return app, base, err
}

// newApp is buildApp for a test that expects the application to start.
func newApp(t testing.TB, vars map[string]string, configure ...func(cfg *laraveldisposable.Config)) (*laravel.App, string) {
	t.Helper()
	app, base, err := buildApp(t, vars, configure...)
	if err != nil {
		t.Fatalf("laravel.New: %v", err)
	}
	return app, base
}

// scoped returns a context with the application of app.
func scoped(app *laravel.App) context.Context {
	return app.Context(context.Background())
}

// runCommand runs a command and returns its output and its exit code.
func runCommand(t *testing.T, app *laravel.App, args ...string) (string, int) {
	t.Helper()
	var out strings.Builder
	err := app.Call(scoped(app), console.New(nil, &out, &out), args...)
	if err == nil {
		return out.String(), 0
	}
	var exit *console.ExitError
	if errors.As(err, &exit) {
		return out.String(), exit.Code
	}
	return out.String(), -1
}

// listServer serves a fixed body on every path.
func listServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// storageFile writes the initial storage list below the application's base path.
func storageFile(t *testing.T, base string, body string) string {
	t.Helper()
	path := filepath.Join(base, "storage", "framework", "disposable_domains.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

var successLine = "Disposable domains list updated successfully."

// disposable:update prints PHP's lines, stores the list and makes it current.
func TestUpdateCommand(t *testing.T) {
	server := listServer(t, `["fresh.example","yopmail.com"]`)
	app, base := newApp(t, map[string]string{"DISPOSABLE_SOURCES": server.URL + "/a.json"})
	output, code := runCommand(t, app, "disposable:update")
	if code != 0 {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	for _, line := range []string{"Fetching from source...", "Saving response to storage...", successLine} {
		if !strings.Contains(output, line) {
			t.Errorf("the output lacks %q: %s", line, output)
		}
	}
	path := filepath.Join(base, "storage", "framework", "disposable_domains.json")
	if data, err := os.ReadFile(path); err != nil || string(data) != `["fresh.example","yopmail.com"]` {
		t.Fatalf("the storage file holds %s (%v)", data, err)
	}
	ctx := scoped(app)
	if !laraveldisposable.From(ctx).IsDisposable(ctx, "x@fresh.example") {
		t.Fatal("the saved list is not the list in use")
	}
	if value, ok, err := cache.Get[jsontext.Value](ctx, disposable.DefaultCacheKey); err != nil || !ok || string(value) != `["fresh.example","yopmail.com"]` {
		t.Fatalf("the cache holds %s (%v, %v), want the saved list", value, ok, err)
	}
}

// Each failure of disposable:update exits 1 without PHP's success line. A failure before the
// write leaves the stored list as it was; a cache that cannot take the list does not undo it.
func TestUpdateCommandFailures(t *testing.T) {
	tests := []struct {
		name      string
		vars      map[string]string
		configure func(cfg *laraveldisposable.Config)
		body      string
		contains  string
		kept      bool // the previous storage file is still there
	}{
		{name: "no sources", configure: func(cfg *laraveldisposable.Config) { cfg.Sources = []string{} }, contains: "No sources are configured", kept: true},
		{name: "unreachable source", vars: map[string]string{"DISPOSABLE_SOURCES": "http://127.0.0.1:1/list.json"}, contains: "fetching the source failed", kept: true},
		{name: "not a list", vars: map[string]string{"DISPOSABLE_SOURCES": "server"}, body: `{"error":"nope"}`, contains: "not a JSON array of non-empty strings", kept: true},
		{name: "empty list", vars: map[string]string{"DISPOSABLE_SOURCES": "server"}, body: `[]`, contains: "the list is empty", kept: true},
		{name: "null entry", vars: map[string]string{"DISPOSABLE_SOURCES": "server"}, body: `[null,"x.example"]`, contains: "entry 0", kept: true},
		// The lock is taken on the store the list is published to, so an unknown store stops the update before it fetches.
		{name: "cache that cannot be resolved", vars: map[string]string{"DISPOSABLE_SOURCES": "server", "DISPOSABLE_CACHE_STORE": "no-such-store"}, body: `["new.example"]`, contains: "Could not lock the update", kept: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vars := maps.Clone(tt.vars)
			if vars["DISPOSABLE_SOURCES"] == "server" {
				vars["DISPOSABLE_SOURCES"] = listServer(t, tt.body).URL
			}
			app, base := newApp(t, vars, tt.configure)
			path := storageFile(t, base, `["keep.example"]`)
			output, code := runCommand(t, app, "disposable:update")
			if code != 1 {
				t.Fatalf("disposable:update exited %d, want 1: %s", code, output)
			}
			if !strings.Contains(output, tt.contains) {
				t.Errorf("the output lacks %q: %s", tt.contains, output)
			}
			if strings.Contains(output, successLine) {
				t.Errorf("the command reports success after a failure: %s", output)
			}
			data, err := os.ReadFile(path)
			switch {
			case tt.kept && (err != nil || string(data) != `["keep.example"]`):
				t.Errorf("the storage file holds %s (%v), want the previous list", data, err)
			case !tt.kept && string(data) != `["new.example"]`:
				t.Errorf("the storage file holds %s (%v), want the saved list", data, err)
			}
		})
	}
}

// Register reads PHP's config from the environment, with PHP's defaults.
func TestRegisterReadsTheEnvironment(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		app, base := newApp(t, nil)
		d := laraveldisposable.From(scoped(app))
		if got := d.Sources(); !slices.Equal(got, []string{laraveldisposable.DefaultSource}) {
			t.Errorf("Sources() = %q", got)
		}
		if want := filepath.Join(base, "storage", "framework", "disposable_domains.json"); d.StoragePath() != want {
			t.Errorf("StoragePath() = %q, want %q", d.StoragePath(), want)
		}
		if d.CacheKey() != disposable.DefaultCacheKey || d.IncludeSubdomains() || len(d.Whitelist()) != 0 {
			t.Error("a default differs from the PHP config")
		}
	})
	t.Run("variables", func(t *testing.T) {
		app, base := newApp(t, map[string]string{
			"DISPOSABLE_SOURCES":            "https://lists.example/a.json, /tmp/b.json",
			"DISPOSABLE_STORAGE":            "var/lists.json",
			"DISPOSABLE_WHITELIST":          "yopmail.com, mailinator.com",
			"DISPOSABLE_INCLUDE_SUBDOMAINS": "true",
			"DISPOSABLE_CACHE_KEY":          "lists:disposable",
			"DISPOSABLE_CACHE_TTL":          "48h",
			"DISPOSABLE_REFRESH_INTERVAL":   "30s",
			"DISPOSABLE_MX_TIMEOUT":         "2s",
		})
		ctx := scoped(app)
		d := laraveldisposable.From(ctx)
		if got := d.Sources(); !slices.Equal(got, []string{"https://lists.example/a.json", "/tmp/b.json"}) {
			t.Errorf("Sources() = %q", got)
		}
		if want := filepath.Join(base, "var", "lists.json"); d.StoragePath() != want {
			t.Errorf("StoragePath() = %q, want %q: a relative path joins the base path", d.StoragePath(), want)
		}
		if got := d.Whitelist(); !slices.Equal(got, []string{"yopmail.com", "mailinator.com"}) {
			t.Errorf("Whitelist() = %q", got)
		}
		if d.CacheKey() != "lists:disposable" || !d.IncludeSubdomains() {
			t.Error("DISPOSABLE_CACHE_KEY or DISPOSABLE_INCLUDE_SUBDOMAINS was not read")
		}
		if !d.IsDisposable(ctx, "x@sub.0-00.usa.cc") || d.IsDisposable(ctx, "x@yopmail.com") || d.IsDisposable(ctx, "x@sub.mailinator.com") {
			t.Error("the whitelist or subdomain matching was not applied to the bundled list")
		}
	})
	t.Run("blank sources select the default", func(t *testing.T) {
		for _, blank := range []string{"", "null", "(empty)", "empty"} {
			app, _ := newApp(t, map[string]string{"DISPOSABLE_SOURCES": blank})
			if got := laraveldisposable.From(scoped(app)).Sources(); !slices.Equal(got, []string{laraveldisposable.DefaultSource}) {
				t.Errorf("DISPOSABLE_SOURCES=%q gives %q", blank, got)
			}
		}
	})
	t.Run("configure functions come last", func(t *testing.T) {
		var seen laraveldisposable.Config
		app, _ := newApp(t, map[string]string{"DISPOSABLE_CACHE_KEY": "from-env"}, func(cfg *laraveldisposable.Config) {
			seen = *cfg
			cfg.CacheKey = "from-code"
			cfg.Sources = []string{}
		})
		if seen.CacheKey != "from-env" || !slices.Equal(seen.Sources, []string{laraveldisposable.DefaultSource}) {
			t.Errorf("the configure function saw %q and %q, want the environment's values", seen.CacheKey, seen.Sources)
		}
		d := laraveldisposable.From(scoped(app))
		if d.CacheKey() != "from-code" || len(d.Sources()) != 0 {
			t.Errorf("CacheKey() = %q and Sources() = %q, want the configure function's values", d.CacheKey(), d.Sources())
		}
	})
}

// A setting that cannot work stops the application at start: from the environment or from a
// configure function.
func TestRegisterRejectsInvalidSettings(t *testing.T) {
	for name, tt := range map[string]struct {
		vars      map[string]string
		configure func(cfg *laraveldisposable.Config)
		contains  string
	}{
		"invalid duration in the environment": {vars: map[string]string{"DISPOSABLE_CACHE_TTL": "soon"}, contains: "DISPOSABLE_CACHE_TTL"},
		"negative refresh interval":           {vars: map[string]string{"DISPOSABLE_REFRESH_INTERVAL": "-1m"}, contains: "DISPOSABLE_REFRESH_INTERVAL"},
		"zero MX timeout":                     {vars: map[string]string{"DISPOSABLE_MX_TIMEOUT": "0s"}, contains: "DISPOSABLE_MX_TIMEOUT"},
		"invalid configure function":          {configure: func(cfg *laraveldisposable.Config) { cfg.MXTimeout = -time.Second }, contains: "MX timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			app, _, err := buildApp(t, tt.vars, tt.configure)
			if app != nil {
				app.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("laravel.New = %v, want an error naming %s", err, tt.contains)
			}
		})
	}
}

// A cached value that is not valid JSON is removed and the storage file is read, where PHP
// flushed a string its old version had stored. With the cache off, nothing goes there.
func TestCacheBridge(t *testing.T) {
	app, base := newApp(t, nil)
	ctx := scoped(app)
	store := cache.From(ctx)
	key := app.Config().Cache.Prefix + disposable.DefaultCacheKey
	if err := store.Store().Put(ctx, key, []byte(`not json`), time.Hour); err != nil {
		t.Fatal(err)
	}
	storageFile(t, base, `["stored.example"]`)
	d := laraveldisposable.From(ctx)
	if err := d.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if !d.IsDisposable(ctx, "x@stored.example") || d.IsDisposable(ctx, "x@yopmail.com") {
		t.Fatal("the storage list is not in use")
	}
	if _, ok, err := store.Get[jsontext.Value](ctx, disposable.DefaultCacheKey); err != nil || ok {
		t.Fatalf("the invalid cached value is still there (%v, %v)", ok, err)
	}

	off, _ := newApp(t, map[string]string{"DISPOSABLE_CACHE_ENABLED": "false"})
	offCtx := scoped(off)
	if err := laraveldisposable.From(offCtx).SaveToStorage(offCtx, []string{"saved.example"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := cache.Get[jsontext.Value](offCtx, disposable.DefaultCacheKey); err != nil || ok {
		t.Fatalf("the cache holds the list although it is disabled (%v, %v)", ok, err)
	}
}

// No error the command prints repeats a source: a URL can carry a token in its query.
func TestUpdateCommandPrintsNoSourceSecrets(t *testing.T) {
	server := listServer(t, `{"not":"a list"}`)
	app, _ := newApp(t, map[string]string{
		"DISPOSABLE_SOURCES":       server.URL + "/list.json?token=T0KEN-query",
		"DISPOSABLE_CACHE_ENABLED": "false",
	})
	output, code := runCommand(t, app, "disposable:update")
	if code != 1 {
		t.Fatalf("disposable:update exited %d, want 1: %s", code, output)
	}
	for _, leak := range []string{"T0KEN-query", server.URL} {
		if strings.Contains(output, leak) {
			t.Errorf("the output repeats %q: %s", leak, output)
		}
	}
	if !strings.Contains(output, "source 1: ") {
		t.Errorf("the output does not name the failing source by its position: %s", output)
	}
}

// Over a shared cache two updates cannot run at once: a second one finds the lock.
func TestUpdateCommandLocksSharedUpdates(t *testing.T) {
	server := listServer(t, `["fresh.example"]`)
	app, _ := newApp(t, map[string]string{"DISPOSABLE_SOURCES": server.URL})
	ctx := scoped(app)
	// Hold the lock the command takes, as a running update would.
	lock := cache.Lock("disposable-domains:update", time.Minute)
	if ok, err := lock.Acquire(ctx); err != nil || !ok {
		t.Fatalf("acquiring the lock: %v", err)
	}
	defer lock.Release(ctx)
	output, code := runCommand(t, app, "disposable:update")
	if code != 1 || !strings.Contains(output, "Another disposable:update is already running.") {
		t.Fatalf("disposable:update exited %d: %s", code, output)
	}
	if laraveldisposable.From(ctx).IsDisposable(ctx, "x@fresh.example") {
		t.Fatal("a blocked update changed the list")
	}
	lock.Release(ctx)
	if output, code := runCommand(t, app, "disposable:update"); code != 0 {
		t.Fatalf("disposable:update exited %d once the lock was free: %s", code, output)
	}
}
