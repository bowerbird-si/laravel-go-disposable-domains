package disposable_test

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// listServer serves a JSON list, with the status and the redirects a test asks for.
func listServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func TestDefaultFetcherHTTP(t *testing.T) {
	server := listServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/list.json":
			_, _ = w.Write([]byte(`["a.example"]`))
		case "/redirect":
			http.Redirect(w, r, "/list.json", http.StatusFound)
		case "/large":
			_, _ = w.Write([]byte(`["` + strings.Repeat("a", 100) + `"]`))
		case "/missing":
			http.NotFound(w, r)
		default:
			_, _ = w.Write([]byte(`["x"]`))
		}
	})
	ctx := context.Background()
	fetcher, err := disposable.NewDefaultFetcher(disposable.WithMaxBytes(40))
	if err != nil {
		t.Fatal(err)
	}
	for path, wantErr := range map[string]error{
		"/list.json": nil,
		"/redirect":  nil,
		"/missing":   disposable.ErrFetch,
		"/large":     disposable.ErrTooLarge,
	} {
		data, err := fetcher.Fetch(ctx, server.URL+path)
		if !errors.Is(err, wantErr) {
			t.Errorf("Fetch(%s) error = %v, want %v", path, err, wantErr)
		}
		if err == nil && string(data) != `["a.example"]` {
			t.Errorf("Fetch(%s) = %s", path, data)
		}
	}

	t.Run("a custom client keeps the limit", func(t *testing.T) {
		custom, err := disposable.NewDefaultFetcher(disposable.WithHTTPClient(&http.Client{Timeout: time.Minute}), disposable.WithMaxBytes(40))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := custom.Fetch(ctx, server.URL+"/large"); !errors.Is(err, disposable.ErrTooLarge) {
			t.Fatalf("Fetch = %v, want ErrTooLarge", err)
		}
	})
	t.Run("the fetch timeout bounds a slow server", func(t *testing.T) {
		slow := listServer(t, func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(5 * time.Second)
		})
		impatient, err := disposable.NewDefaultFetcher(disposable.WithFetchTimeout(50 * time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if _, err := impatient.Fetch(ctx, slow.URL); !errors.Is(err, disposable.ErrFetch) {
			t.Fatalf("Fetch = %v, want ErrFetch", err)
		}
		if time.Since(start) > 4*time.Second {
			t.Fatalf("Fetch took %s", time.Since(start))
		}
	})
	t.Run("credentials never reach an error", func(t *testing.T) {
		_, err := fetcher.Fetch(ctx, "http://user:s3cret@127.0.0.1:1/list.json")
		if err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Fatalf("Fetch error = %v, want one without the password", err)
		}
	})
	t.Run("the user agent names the module", func(t *testing.T) {
		var agent string
		seen := listServer(t, func(w http.ResponseWriter, r *http.Request) {
			agent = r.Header.Get("User-Agent")
			_, _ = w.Write([]byte(`["a.example"]`))
		})
		if _, err := fetcher.Fetch(ctx, seen.URL); err != nil {
			t.Fatal(err)
		}
		if agent != "laravel-go-disposable-domains/"+disposable.Version {
			t.Fatalf("User-Agent = %q", agent)
		}
	})
}

func TestDefaultFetcherFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "list.json")
	if err := os.WriteFile(path, []byte(`["a.example"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	fetcher, err := disposable.NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data, err := fetcher.Fetch(ctx, path)
	if err != nil || string(data) != `["a.example"]` {
		t.Fatalf("Fetch(file) = %s, %v", data, err)
	}
	for source, want := range map[string]error{
		filepath.Join(dir, "missing.json"): disposable.ErrFetch,
		dir:                                disposable.ErrFetch,
		"":                                 disposable.ErrUnsupportedSource,
		"ftp://lists.example/domains.json": disposable.ErrUnsupportedSource,
		"file://" + path:                   disposable.ErrUnsupportedSource,
	} {
		if _, err := fetcher.Fetch(ctx, source); !errors.Is(err, want) {
			t.Errorf("Fetch(%q) error = %v, want %v", source, err, want)
		}
	}
	if _, err := fetcher.Fetch(ctx, filepath.Join(dir, "missing.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("a missing file does not report fs.ErrNotExist")
	}
}

func TestNewDefaultFetcherRejectsInvalidOptions(t *testing.T) {
	for _, opts := range [][]disposable.FetcherOption{
		{disposable.WithHTTPClient(nil)},
		{disposable.WithFetchTimeout(0)},
		{disposable.WithMaxBytes(0)},
		{disposable.WithMaxBytes(disposable.MaxListBytes + 1)},
	} {
		if _, err := disposable.NewDefaultFetcher(opts...); err == nil {
			t.Errorf("NewDefaultFetcher(%v) returned no error", opts)
		}
	}
	if _, err := disposable.NewDefaultFetcher(nil); err != nil {
		t.Fatalf("a nil option is skipped: %v", err)
	}
}

// Fetch merges the sources in order with duplicates kept, as array_merge does.
func TestFetch(t *testing.T) {
	fetcher := disposable.FetcherFunc(func(_ context.Context, source string) ([]byte, error) {
		return []byte(`["` + source + `","shared.example"]`), nil
	})
	d, err := disposable.New(disposable.WithFetcher(fetcher), disposable.WithSources("https://u:p@lists.example/a.json", "https://lists.example/b.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.Fetch(context.Background())
	want := []string{"https://u:p@lists.example/a.json", "shared.example", "https://lists.example/b.json", "shared.example"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("Fetch = %q, %v; want %q", got, err, want)
	}
	if got := d.Sources(); !slices.Equal(got, []string{"https://u:p@lists.example/a.json", "https://lists.example/b.json"}) {
		t.Fatalf("Sources() = %q", got)
	}

	none, err := disposable.New(disposable.WithSources())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := none.Fetch(context.Background()); !errors.Is(err, disposable.ErrNoSources) {
		t.Errorf("Fetch without sources = %v, want ErrNoSources", err)
	}

	broken := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) {
		return nil, disposable.ErrFetch
	})
	second := disposable.FetcherFunc(func(_ context.Context, source string) ([]byte, error) {
		if strings.HasSuffix(source, "bad.json") {
			return []byte(`{"a":1}`), nil
		}
		return []byte(`["good.example"]`), nil
	})
	d, _ = disposable.New(disposable.WithFetcher(second), disposable.WithSources("https://lists.example/good.json", "https://u:p@lists.example/bad.json"))
	if _, err := d.Fetch(context.Background()); !errors.Is(err, disposable.ErrInvalidList) || strings.Contains(err.Error(), "u:p") {
		t.Errorf("Fetch error = %v, want ErrInvalidList naming the source without its credentials", err)
	}
	d, _ = disposable.New(disposable.WithFetcher(broken), disposable.WithSources("https://lists.example/a.json"))
	if _, err := d.Fetch(context.Background()); !errors.Is(err, disposable.ErrFetch) {
		t.Errorf("Fetch = %v, want ErrFetch", err)
	}
	empty := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) { return []byte(`[]`), nil })
	d, _ = disposable.New(disposable.WithFetcher(empty), disposable.WithSources("x"))
	if _, err := d.Fetch(context.Background()); !errors.Is(err, disposable.ErrEmptyList) {
		t.Errorf("Fetch of an empty list = %v, want ErrEmptyList", err)
	}
}

// Update is disposable:update: fetch, save, make the list current, publish it.
func TestUpdate(t *testing.T) {
	server := listServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`["fresh.example","yopmail.com"]`))
	})
	cache := &spyCache{values: map[string][]byte{}}
	d := newList(t, []string{"old.example"}, disposable.WithCache(cache), disposable.WithSources(server.URL+"/a.json", server.URL+"/b.json"))
	count, err := d.Update(context.Background())
	if err != nil || count != 4 {
		t.Fatalf("Update = %d, %v; want 4 entries and no error", count, err)
	}
	want := []byte(`["fresh.example","yopmail.com","fresh.example","yopmail.com"]`)
	if data, _ := os.ReadFile(d.StoragePath()); !slices.Equal(data, want) {
		t.Fatalf("the storage file holds %s, want %s", data, want)
	}
	if puts, _ := cache.writes(); puts != 1 || !slices.Equal(cache.puts[0].value, want) {
		t.Fatalf("the cache received %d puts, want one holding %s", puts, want)
	}
	if !d.IsDisposable(context.Background(), "x@fresh.example") || d.IsDisposable(context.Background(), "x@old.example") {
		t.Fatal("the updated list is not in use")
	}
	if got := d.Domains(context.Background()); !slices.Equal(got, []string{"fresh.example", "yopmail.com", "fresh.example", "yopmail.com"}) {
		t.Fatalf("Domains() = %q", got)
	}
}

// A failed update leaves the storage file, the cache and the list untouched.
func TestUpdateFailurePreservesStorage(t *testing.T) {
	cache := &spyCache{values: map[string][]byte{}}
	var broken disposable.FetcherFunc = func(context.Context, string) ([]byte, error) {
		return []byte(`[null,"x.example"]`), nil
	}
	d := newList(t, []string{"keep.example"}, disposable.WithCache(cache), disposable.WithFetcher(broken), disposable.WithSources("one", "two"))
	before, _ := os.ReadFile(d.StoragePath())
	count, err := d.Update(context.Background())
	if err == nil || count != 0 {
		t.Fatalf("Update = %d, %v; want 0 and an error", count, err)
	}
	if after, _ := os.ReadFile(d.StoragePath()); !slices.Equal(after, before) {
		t.Fatalf("the storage file changed: %s", after)
	}
	if puts, _ := cache.writes(); puts != 0 {
		t.Fatalf("the cache received %d puts, want none", puts)
	}
	if !d.IsDisposable(context.Background(), "x@keep.example") || d.IsDisposable(context.Background(), "x@x.example") {
		t.Fatal("the list in use changed")
	}
}

// A source can carry credentials in its user information and a token in its query. No error
// repeats them: a failing source is named by its position, and an error gives its category.
func TestSourceErrorsCarryNoURL(t *testing.T) {
	const (
		user  = "S3CRET-user"
		token = "T0KEN-query"
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/list" {
			_, _ = w.Write([]byte(`{"not":"a list"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) { time.Sleep(2 * time.Second) }))
	t.Cleanup(slow.Close)
	sources := map[string]struct {
		source   string
		contains string
	}{
		"malformed URL":      {"http://" + user + ":pw@%zz%" + token + "/list.json", "not a valid URL"},
		"unsupported scheme": {"ftp://" + user + ":" + token + "@lists.example/list.json", "only http and https"},
		"transport failure":  {"http://" + user + ":pw@127.0.0.1:1/list.json?" + token, "the request failed"},
		"timed out":          {slow.URL + "/list.json?" + token, "the request timed out"},
		"non-2xx status":     {server.URL + "/missing?" + token, "status 404"},
		"invalid list":       {server.URL + "/list?" + token, "not a JSON array"},
		"missing local file": {filepath.Join(t.TempDir(), token, "missing.json"), "does not exist"},
	}
	ctx := context.Background()
	for name, tt := range sources {
		t.Run(name, func(t *testing.T) {
			fetcher, err := disposable.NewDefaultFetcher(disposable.WithFetchTimeout(200 * time.Millisecond))
			if err != nil {
				t.Fatal(err)
			}
			// The first source is a local server with a valid list, so the second one is the failure.
			first := listServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`["first.example"]`)) })
			d, err := disposable.New(disposable.WithFetcher(fetcher), disposable.WithSources(first.URL, tt.source))
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Fetch(ctx)
			if err == nil || !strings.Contains(err.Error(), "source 2: ") || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("Fetch error = %v, want source 2 named with its category", err)
			}
			for _, leak := range []string{user, token, "pw@"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("the error repeats %q: %q", leak, err.Error())
				}
			}
		})
	}
}
