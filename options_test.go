package disposable_test

import (
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// An option with an invalid value stops New, so a mistake surfaces at construction and not at
// the first check.
func TestNewRejectsInvalidOptions(t *testing.T) {
	tests := map[string][]disposable.Option{
		"empty cache key":          {disposable.WithCacheKey("")},
		"zero cache TTL":           {disposable.WithCacheTTL(0)},
		"negative refresh":         {disposable.WithRefreshInterval(-time.Second)},
		"zero MX timeout":          {disposable.WithMXTimeout(0)},
		"empty source":             {disposable.WithSources("https://lists.example", "")},
		"nil fetcher":              {disposable.WithFetcher(nil)},
		"nil MX resolver":          {disposable.WithMXResolver(nil)},
		"nil error handler":        {disposable.WithErrorHandler(nil)},
		"no sources":               {disposable.WithSources()},
		"cache without a key":      {disposable.WithCache(nil), disposable.WithCacheKey("")},
		"zero refresh is allowed":  {disposable.WithRefreshInterval(0)},
		"no whitelist is fine":     {disposable.WithWhitelist()},
		"whitelist with junk":      {disposable.WithWhitelist("yopmail.com", "", "@x")},
		"a longer refresh is fine": {disposable.WithRefreshInterval(time.Hour)},
	}
	for name, opts := range tests {
		d, err := disposable.New(append([]disposable.Option{nil}, opts...)...)
		switch name {
		case "zero refresh is allowed", "no whitelist is fine", "whitelist with junk", "a longer refresh is fine", "no sources":
			if err != nil {
				t.Errorf("%s: New = %v, want no error", name, err)
			}
			if name == "no sources" && (d == nil || len(d.Sources()) != 0) {
				t.Errorf("%s: Sources() = %v", name, d)
			}
		default:
			if err == nil {
				t.Errorf("%s: New returned no error", name)
			}
		}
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
