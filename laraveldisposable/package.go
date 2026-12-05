// Package laraveldisposable installs the disposable package in Laravel for Go: settings from
// the environment, the service, the Indisposable validation rule and the disposable:update
// command. It is the Laravel adapter of a Go port of
// propaganistas/laravel-disposable-email.
//
// Community package, not affiliated with Laravel.
package laraveldisposable

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/db"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// DefaultSource is the source PHP's config ships: config('disposable-email.sources').
const DefaultSource = disposable.DefaultSource

// Config is the package's settings, PHP's config/disposable-email.php. New's configure
// functions change it after the package reads the environment.
type Config struct {
	// Sources are the http and https URLs, or local paths, that disposable:update fetches.
	// DISPOSABLE_SOURCES sets it, comma-separated; unset, blank, "null" and "empty" all mean
	// DefaultSource. An application that wants no sources sets []string{} here.
	Sources []string
	// Fetcher reads one source; nil uses disposable.NewDefaultFetcher(). PHP: config fetcher.
	Fetcher disposable.Fetcher
	// StoragePath is the file disposable:update writes. A relative path is relative to the
	// application's base path. DISPOSABLE_STORAGE sets it; the default is
	// storage/framework/disposable_domains.json, as in PHP.
	StoragePath string
	// Whitelist lists domains that are never disposable. DISPOSABLE_WHITELIST sets it,
	// comma-separated.
	Whitelist []string
	// IncludeSubdomains matches subdomains of listed domains. DISPOSABLE_INCLUDE_SUBDOMAINS
	// sets it.
	IncludeSubdomains bool
	// Cache keeps the list in a cache store shared between processes. DISPOSABLE_CACHE_ENABLED
	// sets it.
	Cache bool
	// CacheStore names the cache store; "" or "default" is the application's default store.
	// DISPOSABLE_CACHE_STORE sets it.
	CacheStore string
	// CacheKey is the cache key. DISPOSABLE_CACHE_KEY sets it.
	CacheKey string
	// CacheTTL is how long the cache keeps the list. DISPOSABLE_CACHE_TTL sets it.
	CacheTTL time.Duration
	// RefreshInterval is how often the list reloads; 0 loads once. DISPOSABLE_REFRESH_INTERVAL
	// sets it.
	RefreshInterval time.Duration
	// MXResolver looks up MX records; nil uses net.DefaultResolver.
	MXResolver disposable.MXResolver
	// MXTimeout bounds one MX lookup. DISPOSABLE_MX_TIMEOUT sets it.
	MXTimeout time.Duration
}

// Package is the Laravel package, PHP's DisposableEmailServiceProvider. Install it with
// laravel.Options.Packages.
type Package struct {
	configure []func(cfg *Config)
}

// New returns the package. Each configure function changes the settings after the package
// reads them from the environment.
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: configure}
}

// Register reads the settings, builds the service without I/O, and registers the service and
// the disposable:update command: PHP's register() and boot(). It builds everything again on
// each call, so an application that registers twice gets the same registrations.
//
// An invalid setting from a configure function is returned as an error; an invalid
// environment variable is reported by the framework with the others.
func (p *Package) Register(app *laravel.Registrar) error {
	env := app.Env()
	cfg := DefaultConfig(env, app.Config().App)
	for _, change := range p.configure {
		if change != nil {
			change(&cfg)
		}
	}
	if cfg.StoragePath != "" && !filepath.IsAbs(cfg.StoragePath) {
		cfg.StoragePath = filepath.Join(app.Config().App.BasePath, cfg.StoragePath)
	}
	opts := []disposable.Option{
		disposable.WithWhitelist(cfg.Whitelist...),
		disposable.WithIncludeSubdomains(cfg.IncludeSubdomains),
		disposable.WithStoragePath(cfg.StoragePath),
		disposable.WithCacheKey(cfg.CacheKey),
		disposable.WithCacheTTL(cfg.CacheTTL),
		disposable.WithRefreshInterval(cfg.RefreshInterval),
		disposable.WithSources(cfg.Sources...),
		disposable.WithMXTimeout(cfg.MXTimeout),
		disposable.WithErrorHandler(reportLoadError),
	}
	if cfg.Fetcher != nil {
		opts = append(opts, disposable.WithFetcher(cfg.Fetcher))
	}
	if cfg.MXResolver != nil {
		opts = append(opts, disposable.WithMXResolver(cfg.MXResolver))
	}
	if cfg.Cache {
		opts = append(opts, disposable.WithCache(cacheBridge{store: cfg.CacheStore}))
	}
	domains, err := disposable.New(opts...)
	if err != nil {
		return fmt.Errorf("laraveldisposable: %w", err)
	}
	app.Services(domains)
	app.Commands(&updateCommand{domains: domains})
	return nil
}

// DefaultConfig returns the settings the package reads from env for an application with app's
// paths: PHP's config/disposable-email.php with its defaults.
func DefaultConfig(env *config.Env, app config.App) Config {
	cfg := Config{
		Sources:           []string{DefaultSource},
		StoragePath:       app.StoragePath("framework", "disposable_domains.json"),
		Whitelist:         env.List("DISPOSABLE_WHITELIST"),
		IncludeSubdomains: env.Bool("DISPOSABLE_INCLUDE_SUBDOMAINS", false),
		Cache:             env.Bool("DISPOSABLE_CACHE_ENABLED", true),
		CacheStore:        env.String("DISPOSABLE_CACHE_STORE", ""),
		CacheKey:          env.String("DISPOSABLE_CACHE_KEY", disposable.DefaultCacheKey),
		CacheTTL:          duration(env, "DISPOSABLE_CACHE_TTL", disposable.DefaultCacheTTL, false),
		RefreshInterval:   duration(env, "DISPOSABLE_REFRESH_INTERVAL", disposable.DefaultRefreshInterval, true),
		MXTimeout:         duration(env, "DISPOSABLE_MX_TIMEOUT", disposable.DefaultMXTimeout, false),
	}
	// A blank DISPOSABLE_SOURCES is unset to config.Env, so it selects the default as well.
	if sources := env.List("DISPOSABLE_SOURCES"); len(sources) > 0 {
		cfg.Sources = sources
	}
	if path := env.String("DISPOSABLE_STORAGE", ""); path != "" {
		cfg.StoragePath = path
	}
	return cfg
}

func duration(env *config.Env, name string, fallback time.Duration, zeroAllowed bool) time.Duration {
	rule := "isn't a positive duration such as 720h"
	if zeroAllowed {
		rule = "isn't a duration such as 1m, or 0"
	}
	return env.Value(name, fallback, func(value string) (time.Duration, error) {
		d, err := time.ParseDuration(value)
		switch {
		case err != nil || d < 0 || d == 0 && !zeroAllowed:
			return 0, errors.New(rule)
		}
		return d, nil
	})
}

// From returns the service of the application in ctx, PHP's DisposableDomains facade and
// app('disposable_email.domains'). It panics when ctx carries no application or the package is
// not installed.
func From(ctx context.Context) *disposable.Domains {
	return laravel.ServicesOf[*disposable.Domains](ctx)
}

// cacheBridge adapts a Laravel cache store to disposable.Cache. The store resolves lazily on
// each call, because Register has no context to resolve it with.
type cacheBridge struct {
	store string
}

// cacheTimeout bounds one cache call, so a slow store cannot hold a request.
const cacheTimeout = 2 * time.Second

// cacheContext bounds cache operations, keeps them outside the caller's transaction, and reads
// from the writer.
func cacheContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(db.ReadFromWriter(db.Outside(ctx)), cacheTimeout)
}

// client returns the application's cache, or the named store. An unknown or unavailable store
// is returned as an error instead of the panic the cache raises.
func (b cacheBridge) client(ctx context.Context) (c *cache.Cache, err error) {
	defer func() {
		if failed := recover(); failed != nil {
			store := b.store
			if store == "" {
				store = "default"
			}
			err = fmt.Errorf("laraveldisposable: cannot resolve the cache store %q: %v", store, failed)
		}
	}()
	if b.store != "" && b.store != "default" {
		return cache.Use(b.store).Resolve(ctx), nil
	}
	return cache.From(ctx), nil
}

// Get returns the cached list. A value that is not valid JSON is reported as ErrInvalidList,
// so the service flushes it as PHP did, rather than as a store failure.
func (b cacheBridge) Get(ctx context.Context, key string) ([]byte, bool, error) {
	ctx, cancel := cacheContext(ctx)
	defer cancel()
	c, err := b.client(ctx)
	if err != nil {
		return nil, false, err
	}
	value, ok, err := c.Get[jsontext.Value](ctx, key)
	if err != nil {
		var syntax *jsontext.SyntacticError
		if errors.As(err, &syntax) {
			return nil, ok, fmt.Errorf("%w: %w", disposable.ErrInvalidList, err)
		}
		return nil, false, err
	}
	return value, ok, nil
}

// Put stores the list for ttl.
func (b cacheBridge) Put(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	ctx, cancel := cacheContext(ctx)
	defer cancel()
	c, err := b.client(ctx)
	if err != nil {
		return err
	}
	return c.Put(ctx, key, jsontext.Value(value), ttl)
}

// Forget removes the list.
func (b cacheBridge) Forget(ctx context.Context, key string) error {
	ctx, cancel := cacheContext(ctx)
	defer cancel()
	c, err := b.client(ctx)
	if err != nil {
		return err
	}
	return c.Forget(ctx, key)
}

// reportLoadError passes a load error to the application. Outside an application, where
// laravel.Report would panic, it logs the error instead.
func reportLoadError(ctx context.Context, err error) {
	defer func() {
		if recover() != nil {
			slog.Default().ErrorContext(context.Background(), "disposable: the domain list could not be loaded as configured", "error", err)
		}
	}()
	laravel.Report(ctx, err)
}
