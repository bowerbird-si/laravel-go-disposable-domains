package disposable_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

const (
	sourceUser  = "S3CRET-user"
	sourceToken = "T0KEN-query"
)

// sourceSecrets is what a source can carry, and no error may repeat.
var sourceSecrets = []string{sourceUser, "pw@", sourceToken, "lists.example"}

// forms is err as every verb of the fmt package prints it.
func forms(err error) string {
	return fmt.Sprintf("%v | %+v | %#v", err, err, err)
}

// tree returns err and everything below it, through Unwrap.
func tree(err error) []error {
	var nodes []error
	var walk func(error)
	walk = func(err error) {
		if err == nil {
			return
		}
		nodes = append(nodes, err)
		switch err := err.(type) {
		case interface{ Unwrap() error }:
			walk(err.Unwrap())
		case interface{ Unwrap() []error }:
			for _, child := range err.Unwrap() {
				walk(child)
			}
		}
	}
	walk(err)
	return nodes
}

// assertNoSource fails when text, or any error in err's tree, repeats the source. A node is
// read by its text and by its Go-syntax form, where a struct shows its fields.
func assertNoSource(t *testing.T, err error, text string) {
	t.Helper()
	for _, secret := range sourceSecrets {
		if strings.Contains(text, secret) {
			t.Errorf("the text repeats %q: %s", secret, text)
		}
	}
	for _, node := range tree(err) {
		var urlErr *url.Error
		if errors.As(node, &urlErr) {
			t.Errorf("the error tree holds a *url.Error, whose text is %q", urlErr.Error())
		}
		if text := node.Error() + fmt.Sprintf(" %#v", node); strings.Contains(text, sourceToken) || strings.Contains(text, sourceUser) {
			t.Errorf("an error in the tree repeats the source: %s", text)
		}
	}
}

// A custom fetcher's error is not the package's to show: an ordinary HTTP client error repeats
// its URL, with any user information and query. Fetch reports the category, and the cause is
// not reachable from the error: not by text, not by errors.As, not through a wrapper or a
// joined error.
func TestCustomFetcherErrorsCarryNoSource(t *testing.T) {
	const source = "https://" + sourceUser + ":pw@lists.example/list.json?" + sourceToken
	clientErr := &url.Error{Op: "Get", URL: source, Err: errors.New("dial " + source)}
	defaultFetcher, err := disposable.NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	_, own := defaultFetcher.Fetch(context.Background(), "http://"+sourceUser+":pw@127.0.0.1:1/list.json?"+sourceToken)
	for name, tt := range map[string]struct {
		cause    error
		contains string
		is       error
	}{
		"client error":                 {clientErr, "the fetch failed", disposable.ErrFetch},
		"wrapped":                      {fmt.Errorf("getting %s: %w", source, clientErr), "the fetch failed", disposable.ErrFetch},
		"joined":                       {errors.Join(clientErr, fmt.Errorf("and %s", source)), "the fetch failed", disposable.ErrFetch},
		"timed out":                    {&url.Error{Op: "Get", URL: source, Err: context.DeadlineExceeded}, "the fetch timed out", context.DeadlineExceeded},
		"canceled":                     {&url.Error{Op: "Get", URL: source, Err: context.Canceled}, "the fetch was canceled", context.Canceled},
		"too large":                    {fmt.Errorf("%s: %w", source, disposable.ErrTooLarge), "the source is too large", disposable.ErrTooLarge},
		"unsupported":                  {fmt.Errorf("%s: %w", source, disposable.ErrUnsupportedSource), "the source is unsupported", disposable.ErrUnsupportedSource},
		"missing file":                 {&fs.PathError{Op: "open", Path: source, Err: fs.ErrNotExist}, "the fetch failed", fs.ErrNotExist},
		"permission denied":            {&fs.PathError{Op: "open", Path: source, Err: fs.ErrPermission}, "the fetch failed", fs.ErrPermission},
		"around the default fetcher's": {fmt.Errorf("while fetching %s: %w", source, own), "the request failed", disposable.ErrFetch},
		"joined with the default's":    {errors.Join(errors.New(source), own), "the request failed", disposable.ErrFetch},
	} {
		t.Run(name, func(t *testing.T) {
			fetcher := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) { return nil, tt.cause })
			d, err := disposable.New(disposable.WithFetcher(fetcher))
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Fetch(context.Background())
			if err == nil || !strings.Contains(err.Error(), "source 1: ") || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("Fetch error = %v, want source 1 named with %q", err, tt.contains)
			}
			if !errors.Is(err, tt.is) {
				t.Errorf("errors.Is(err, %v) is false", tt.is)
			}
			assertNoSource(t, err, forms(err))
		})
	}
}

// The default fetcher's own errors hold no cause either: a source that cannot be reached,
// with credentials in it, and a local file that is missing. The categories stay.
func TestDefaultFetcherErrorsCarryNoCause(t *testing.T) {
	first := listServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`["first.example"]`)) })
	missing := filepath.Join(t.TempDir(), sourceToken, "missing.json")
	for name, tt := range map[string]struct {
		source string
		is     error
	}{
		"unreachable URL": {"http://" + sourceUser + ":pw@127.0.0.1:1/list.json?" + sourceToken, disposable.ErrFetch},
		"missing file":    {missing, fs.ErrNotExist},
	} {
		d, err := disposable.New(disposable.WithSources(first.URL, tt.source))
		if err != nil {
			t.Fatal(err)
		}
		_, err = d.Fetch(context.Background())
		if err == nil || !errors.Is(err, tt.is) {
			t.Fatalf("%s: Fetch error = %v, want one wrapping %v", name, err, tt.is)
		}
		assertNoSource(t, err, forms(err))
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("the missing file exists")
	}
}

// The classifications of a joined error are all kept, whichever comes first, around the default
// fetcher's own errors too. A package sentinel wins over a cancellation in the text.
func TestJoinedFetchErrorsKeepTheirClassifications(t *testing.T) {
	missing := &fs.PathError{Op: "open", Path: "/missing", Err: fs.ErrNotExist}
	denied := &fs.PathError{Op: "open", Path: "/denied", Err: fs.ErrPermission}
	timedOut := &url.Error{Op: "Get", URL: "https://lists.example/", Err: context.DeadlineExceeded}
	defaultFetcher, err := disposable.NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	_, own := defaultFetcher.Fetch(context.Background(), filepath.Join(t.TempDir(), "missing.json"))
	for name, tt := range map[string]struct {
		cause    error
		contains string
		kept     []error
	}{
		"missing file and cancellation":    {errors.Join(missing, context.Canceled), "the fetch was canceled", []error{fs.ErrNotExist, context.Canceled}},
		"too large and cancellation":       {errors.Join(fmt.Errorf("%w: 9 bytes", disposable.ErrTooLarge), context.Canceled), "the source is too large", []error{disposable.ErrTooLarge, context.Canceled}},
		"timeout and permission denied":    {errors.Join(timedOut, denied), "the fetch timed out", []error{context.DeadlineExceeded, fs.ErrPermission}},
		"the default's and a cancellation": {errors.Join(own, context.Canceled), "does not exist", []error{disposable.ErrFetch, fs.ErrNotExist, context.Canceled}},
	} {
		t.Run(name, func(t *testing.T) {
			fetcher := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) { return nil, tt.cause })
			d, err := disposable.New(disposable.WithFetcher(fetcher))
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Fetch(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("Fetch error = %v, want %q", err, tt.contains)
			}
			for _, classification := range tt.kept {
				if !errors.Is(err, classification) {
					t.Errorf("errors.Is(err, %v) is false for %v", classification, err)
				}
			}
		})
	}
}

// referers records the Referer header of every request a server answers.
type referers struct {
	mu     sync.Mutex
	values []string
}

func (r *referers) hit(request *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values = append(r.values, request.Referer())
}

func (r *referers) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.values)
}

// redirectPair is a server that redirects to itself and then to a second server, which
// answers the list. Both record the Referer they were sent.
func redirectPair(t *testing.T, secure bool) (origin, destination *httptest.Server, hopReferers, targetReferers *referers) {
	t.Helper()
	newServer := func(handler http.HandlerFunc) *httptest.Server {
		if secure {
			server := httptest.NewTLSServer(handler)
			t.Cleanup(server.Close)
			return server
		}
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		return server
	}
	hopReferers, targetReferers = &referers{}, &referers{}
	destination = newServer(func(w http.ResponseWriter, r *http.Request) {
		targetReferers.hit(r)
		_, _ = w.Write([]byte(`["target.example"]`))
	})
	origin = newServer(func(w http.ResponseWriter, r *http.Request) {
		hopReferers.hit(r)
		switch r.URL.Path {
		case "/same-origin":
			http.Redirect(w, r, "/cross-origin", http.StatusFound)
		case "/cross-origin":
			http.Redirect(w, r, destination.URL+"/elsewhere", http.StatusFound)
		default:
			http.Redirect(w, r, "/same-origin", http.StatusFound)
		}
	})
	return origin, destination, hopReferers, targetReferers
}

// Go sends the path and query of the URL it was redirected from as the Referer of the next
// request, to another origin included. The default client drops that header on every request,
// so a source's token never travels with a redirect: over plain HTTP and over HTTPS, with an
// injected client too. Such a client is not changed, its own redirect policy still applies,
// and the client keeps Go's limit of ten redirects.
func TestDefaultFetcherSendsNoReferer(t *testing.T) {
	ctx := context.Background()
	for name, secure := range map[string]bool{"plain HTTP": false, "HTTPS": true} {
		t.Run(name, func(t *testing.T) {
			hops, destination, hopReferers, targetReferers := redirectPair(t, secure)
			var opts []disposable.FetcherOption
			if secure {
				pool := x509.NewCertPool()
				pool.AddCert(hops.Certificate())
				pool.AddCert(destination.Certificate())
				client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
				opts = append(opts, disposable.WithHTTPClient(client))
			}
			fetcher, err := disposable.NewDefaultFetcher(opts...)
			if err != nil {
				t.Fatal(err)
			}
			data, err := fetcher.Fetch(ctx, hops.URL+"/list.json?token="+sourceToken)
			if err != nil || string(data) != `["target.example"]` {
				t.Fatalf("Fetch = %q, %v", data, err)
			}
			if got := hopReferers.seen(); !slices.Equal(got, []string{"", "", ""}) {
				t.Errorf("the redirecting server saw the Referer headers %q, want none", got)
			}
			if got := targetReferers.seen(); !slices.Equal(got, []string{""}) {
				t.Errorf("the other origin saw the Referer headers %q, want none", got)
			}
		})
	}

	hops, _, hopReferers, _ := redirectPair(t, false)
	policy := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	fetcher, err := disposable.NewDefaultFetcher(disposable.WithHTTPClient(policy))
	if err != nil {
		t.Fatal(err)
	}
	if policy.Transport != nil {
		t.Error("the client given to WithHTTPClient was changed")
	}
	_, err = fetcher.Fetch(ctx, hops.URL+"/list.json?token="+sourceToken)
	if err == nil || !strings.Contains(err.Error(), "status 302") {
		t.Fatalf("Fetch error = %v, want the first redirect's status: the client's policy ends the redirects", err)
	}
	if got := hopReferers.seen(); !slices.Equal(got, []string{""}) {
		t.Errorf("the server saw the Referer headers %q, want one request without a Referer", got)
	}

	var requests atomic.Int32
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/again", http.StatusFound)
	}))
	t.Cleanup(loop.Close)
	defaultFetcher, err := disposable.NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := defaultFetcher.Fetch(ctx, loop.URL); !errors.Is(err, disposable.ErrFetch) {
		t.Fatalf("Fetch error = %v, want one wrapping ErrFetch", err)
	}
	if got := requests.Load(); got != 10 {
		t.Errorf("the client made %d requests, want 10: Go stops a chain after ten requests", got)
	}
}
