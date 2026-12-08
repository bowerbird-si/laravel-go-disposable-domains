package disposable

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultSource is the source PHP's config ships: config('disposable-email.sources').
const DefaultSource = "https://cdn.jsdelivr.net/gh/disposable/disposable-email-domains@master/domains.json"

// DefaultCacheKey is PHP's config('disposable-email.cache.key').
const DefaultCacheKey = "disposable_email:domains"

// DefaultCacheTTL is how long the cache keeps the list. PHP keeps it until the next update
// ("forever"); the Laravel for Go cache has no entry without an expiry, and 30 days is what the
// Rust port uses as well.
const DefaultCacheTTL = 30 * 24 * time.Hour

// DefaultRefreshInterval is how long a loaded list is reused before the next check reloads it
// from the cache or the storage file. Zero loads the list once.
const DefaultRefreshInterval = time.Minute

// DefaultMXTimeout bounds one MX lookup. PHP's dns_get_record has no timeout of its own.
const DefaultMXTimeout = 5 * time.Second

// maxConcurrentLookups bounds the MX lookups one Domains runs at the same time. A lookup that
// cannot start is skipped, which fails open as a lookup error does.
const maxConcurrentLookups = 64

// settings is everything New configures. It never changes afterwards.
type settings struct {
	whitelist         []string            // as configured
	blocked           map[string]struct{} // the whitelist's match keys
	includeSubdomains bool
	storagePath       string
	cache             Cache
	cacheKey          string
	cacheTTL          time.Duration
	refreshInterval   time.Duration
	sources           []string
	fetcher           Fetcher
	mxResolver        MXResolver
	mxTimeout         time.Duration
	onError           func(ctx context.Context, err error)
}

// Domains is a disposable domain list and its checks, PHP's DisposableDomains. New returns it.
// It is immutable, must not be copied, and is safe for concurrent use.
//
// The list loads on the first check: from the cache when there is one, else from the storage
// file, else the bundled list. A check made RefreshInterval later reloads it, and so does the
// first check after SaveToStorage, Update or FlushStorage; Bootstrap reloads it at once. A load
// never writes the cache: only the write path publishes a list, so a process reading an old
// storage file cannot replace a newer list that another process published.
type Domains struct {
	settings

	mxSlots chan struct{} // bounds concurrent MX lookups

	current atomic.Pointer[snapshot] // the list in use
	loaded  atomic.Int64             // when the last load attempt started, in nanoseconds
	stale   atomic.Bool              // a write or a flush: load again before the next check
	// cacheDistrusted is set when the cache could not be written: the cache then holds an
	// older list, and loads read the storage file until a write reaches it again.
	cacheDistrusted atomic.Bool

	mu sync.Mutex // serialises loads and commits, and guards the fields below

	fromBundled *snapshot // the bundled list without this instance's whitelist, built once
	reported    string    // the last load error given to onError
	now         func() time.Time
}

// New returns a Domains: PHP's new DisposableDomains($cache) followed by its setters. It does no
// I/O. The options are checked here: an empty source or cache key, a duration that is not
// positive or negative as stated, or a nil fetcher or MX resolver makes New return an error. A
// nil cache means no cache. Nothing else is read until the first check.
func New(opts ...Option) (*Domains, error) {
	s := settings{
		cacheKey:        DefaultCacheKey,
		cacheTTL:        DefaultCacheTTL,
		refreshInterval: DefaultRefreshInterval,
		sources:         []string{DefaultSource},
		mxResolver:      net.DefaultResolver,
		mxTimeout:       DefaultMXTimeout,
		onError:         logLoadError,
	}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(&s); err != nil {
			return nil, err
		}
	}
	switch {
	case s.cacheKey == "":
		return nil, errors.New("disposable: the cache key is empty")
	case s.cacheTTL <= 0:
		return nil, fmt.Errorf("disposable: the cache TTL %s is not positive", s.cacheTTL)
	case s.refreshInterval < 0:
		return nil, fmt.Errorf("disposable: the refresh interval %s is negative", s.refreshInterval)
	case s.mxTimeout <= 0:
		return nil, fmt.Errorf("disposable: the MX timeout %s is not positive", s.mxTimeout)
	}
	d := &Domains{mxSlots: make(chan struct{}, maxConcurrentLookups)}
	d.settings = s
	return d, nil
}

// Option configures New.
type Option func(*settings) error

// WithWhitelist sets the domains that are taken off the list, PHP's setWhitelist and the config
// key whitelist. An entry matches like a list entry and removes it, and nothing more: with
// subdomain matching on, a listed domain above it still rejects the address, and so does a
// listed MX host.
func WithWhitelist(domains ...string) Option {
	return func(s *settings) error {
		s.whitelist = slices.Clone(domains)
		s.blocked = keySet(domains)
		return nil
	}
}

// WithIncludeSubdomains makes a subdomain of a listed domain disposable as well, PHP's
// setIncludeSubdomains and the config key include_subdomains.
func WithIncludeSubdomains(include bool) Option {
	return func(s *settings) error {
		s.includeSubdomains = include
		return nil
	}
}

// WithStoragePath sets the file that Update writes and that loading prefers over the bundled
// list, PHP's setStoragePath and the config key storage. Empty, the default, means no storage
// file: the list comes from the cache or the bundled data.
func WithStoragePath(path string) Option {
	return func(s *settings) error {
		s.storagePath = path
		return nil
	}
}

// WithCache keeps the list in c between processes, PHP's constructor argument and the config
// key cache.enabled. A nil cache, typed or not, means no cache.
func WithCache(c Cache) Option {
	return func(s *settings) error {
		if isNil(c) {
			c = nil
		}
		s.cache = c
		return nil
	}
}

// WithCacheKey sets the cache key, PHP's setCacheKey and the config key cache.key. The default
// is DefaultCacheKey.
func WithCacheKey(key string) Option {
	return func(s *settings) error {
		if key == "" {
			return errors.New("disposable: the cache key is empty")
		}
		s.cacheKey = key
		return nil
	}
}

// WithCacheTTL sets how long the cache keeps the list. The default is DefaultCacheTTL. PHP
// kept it until the next update.
func WithCacheTTL(ttl time.Duration) Option {
	return func(s *settings) error {
		if ttl <= 0 {
			return fmt.Errorf("disposable: the cache TTL %s is not positive", ttl)
		}
		s.cacheTTL = ttl
		return nil
	}
}

// WithRefreshInterval sets how long a loaded list is reused before the next check reloads it.
// Zero loads the list once, until a write or Bootstrap reloads it. The default is
// DefaultRefreshInterval.
func WithRefreshInterval(interval time.Duration) Option {
	return func(s *settings) error {
		if interval < 0 {
			return fmt.Errorf("disposable: the refresh interval %s is negative", interval)
		}
		s.refreshInterval = interval
		return nil
	}
}

// WithSources sets what Update fetches: http and https URLs, or paths of local files. PHP's
// config key sources. The default is DefaultSource. No sources means Fetch and Update return
// ErrNoSources.
func WithSources(sources ...string) Option {
	return func(s *settings) error {
		for _, source := range sources {
			if source == "" {
				return errors.New("disposable: a source is empty")
			}
		}
		s.sources = slices.Clone(sources)
		return nil
	}
}

// WithFetcher sets what fetches the sources, PHP's config key fetcher. The default is a
// DefaultFetcher.
func WithFetcher(f Fetcher) Option {
	return func(s *settings) error {
		if isNil(f) {
			return errors.New("disposable: the fetcher is nil")
		}
		s.fetcher = f
		return nil
	}
}

// WithMXResolver sets what resolves MX records, PHP's setMxResolver. The default is
// net.DefaultResolver.
func WithMXResolver(r MXResolver) Option {
	return func(s *settings) error {
		if isNil(r) {
			return errors.New("disposable: the MX resolver is nil")
		}
		s.mxResolver = r
		return nil
	}
}

// WithMXTimeout bounds one MX lookup. The default is DefaultMXTimeout.
func WithMXTimeout(timeout time.Duration) Option {
	return func(s *settings) error {
		if timeout <= 0 {
			return fmt.Errorf("disposable: the MX timeout %s is not positive", timeout)
		}
		s.mxTimeout = timeout
		return nil
	}
}

// WithErrorHandler sets what receives load errors that happen during a check, which has no
// error to return. The same message is passed once per run: it is passed again after a load
// ended with another message or with no error. The default logs it. Bootstrap, SaveToStorage
// and Update return their errors instead.
func WithErrorHandler(handle func(ctx context.Context, err error)) Option {
	return func(s *settings) error {
		if isNil(handle) {
			return errors.New("disposable: the error handler is nil")
		}
		s.onError = handle
		return nil
	}
}

// keySet returns every key the entries match by.
func keySet(entries []string) map[string]struct{} {
	keys := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		for _, key := range entryKeys(entry) {
			keys[key] = struct{}{}
		}
	}
	return keys
}

func logLoadError(ctx context.Context, err error) {
	slog.Default().ErrorContext(ctx, "disposable: the domain list could not be loaded as configured", "error", err)
}

// Whitelist returns a copy of the whitelist as configured, PHP's getWhitelist.
func (d *Domains) Whitelist() []string { return slices.Clone(d.whitelist) }

// IncludeSubdomains reports whether subdomains of listed domains are disposable, PHP's
// getIncludeSubdomains.
func (d *Domains) IncludeSubdomains() bool { return d.includeSubdomains }

// StoragePath returns the storage file path, PHP's getStoragePath. Empty when there is none.
func (d *Domains) StoragePath() string { return d.storagePath }

// CacheKey returns the cache key, PHP's getCacheKey.
func (d *Domains) CacheKey() string { return d.cacheKey }

func (d *Domains) clock() time.Time {
	if d.now != nil {
		return d.now()
	}
	return time.Now()
}

// isNil reports a nil interface and a nil function, pointer, map or slice held in one, so a
// typed nil dependency is refused at construction instead of panicking when it is called.
func isNil(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}
