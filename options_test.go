package disposable_test

import (
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// An option with an invalid value stops New, so a mistake surfaces at construction and not at
// the first check. A nil option is skipped.
func TestNewRejectsInvalidOptions(t *testing.T) {
	tests := map[string][]disposable.Option{
		"empty cache key":     {disposable.WithCacheKey("")},
		"zero cache TTL":      {disposable.WithCacheTTL(0)},
		"negative refresh":    {disposable.WithRefreshInterval(-time.Second)},
		"zero MX timeout":     {disposable.WithMXTimeout(0)},
		"empty source":        {disposable.WithSources("https://lists.example", "")},
		"nil fetcher":         {disposable.WithFetcher(nil)},
		"nil MX resolver":     {disposable.WithMXResolver(nil)},
		"nil error handler":   {disposable.WithErrorHandler(nil)},
		"cache without a key": {disposable.WithCache(nil), disposable.WithCacheKey("")},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			if d, err := disposable.New(append([]disposable.Option{nil}, opts...)...); err == nil {
				t.Errorf("New returned %v and no error", d)
			}
		})
	}
}

// These values are valid: an option may be nil, and a refresh interval of zero loads once.
func TestNewAcceptsEdgeOptions(t *testing.T) {
	tests := map[string][]disposable.Option{
		"no sources":               {disposable.WithSources()},
		"zero refresh":             {disposable.WithRefreshInterval(0)},
		"no whitelist":             {disposable.WithWhitelist()},
		"whitelist with junk":      {disposable.WithWhitelist("yopmail.com", "", "@x")},
		"a longer refresh is fine": {disposable.WithRefreshInterval(time.Hour)},
	}
	for name, opts := range tests {
		t.Run(name, func(t *testing.T) {
			d, err := disposable.New(append([]disposable.Option{nil}, opts...)...)
			if err != nil {
				t.Fatalf("New = %v", err)
			}
			if name == "no sources" && len(d.Sources()) != 0 {
				t.Errorf("Sources() = %q", d.Sources())
			}
		})
	}
}

// The defaults are the PHP config's.
func TestDefaults(t *testing.T) {
	d, err := disposable.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Sources(); len(got) != 1 || got[0] != disposable.DefaultSource {
		t.Errorf("Sources() = %q", got)
	}
	if d.CacheKey() != "disposable_email:domains" || d.CacheKey() != disposable.DefaultCacheKey {
		t.Errorf("CacheKey() = %q", d.CacheKey())
	}
	if disposable.DefaultCacheTTL != 30*24*time.Hour || disposable.DefaultRefreshInterval != time.Minute || disposable.DefaultMXTimeout != 5*time.Second {
		t.Error("a default constant changed")
	}
}
