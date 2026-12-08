package disposable

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
)

// DefaultFetchTimeout bounds one HTTP request of the DefaultFetcher. PHP's file_get_contents had
// the default socket timeout of 60 seconds. Local files are read without a deadline: they are
// opened without blocking and must be regular files.
const DefaultFetchTimeout = 30 * time.Second

// DefaultMaxSourceBytes is the largest source the DefaultFetcher reads.
const DefaultMaxSourceBytes int64 = MaxListBytes

// Fetcher reads one source, PHP's Contracts\Fetcher::handle($url). It returns the raw bytes;
// the package parses and checks them, so a Fetcher never decides what a valid list is.
//
// A Fetcher's error text is not shown to users: Fetch reports a custom fetcher's error by its
// category only, because the text may repeat a source that carries credentials or a token.
type Fetcher interface {
	Fetch(ctx context.Context, source string) ([]byte, error)
}

// FetcherFunc adapts a function to a Fetcher.
type FetcherFunc func(ctx context.Context, source string) ([]byte, error)

// Fetch calls f.
func (f FetcherFunc) Fetch(ctx context.Context, source string) ([]byte, error) {
	return f(ctx, source)
}

// MXResolver looks up the MX records of a domain, PHP's setMxResolver closure. *net.Resolver
// satisfies it. The name is the email domain in its ASCII form with its root dot, an absolute
// DNS name, so the resolver adds no search suffix. The context ends after WithMXTimeout.
// Records returned together with an error are used as well.
type MXResolver interface {
	LookupMX(ctx context.Context, name string) ([]*net.MX, error)
}

// MXResolverFunc adapts a function to an MXResolver.
type MXResolverFunc func(ctx context.Context, name string) ([]*net.MX, error)

// LookupMX calls f.
func (f MXResolverFunc) LookupMX(ctx context.Context, name string) ([]*net.MX, error) {
	return f(ctx, name)
}

// DefaultFetcher reads http and https URLs and regular local files, PHP's
// Fetcher\DefaultFetcher. Build it with NewDefaultFetcher.
//
// Its errors never hold a source: the text gives a category, and the error keeps no cause that
// a formatter or errors.As could reach. What stays is what errors.Is can ask: a timeout, a
// cancellation, a missing file and a permission denial.
type DefaultFetcher struct {
	client   *http.Client
	timeout  time.Duration
	maxBytes int64
}

// FetcherOption configures NewDefaultFetcher.
type FetcherOption func(*DefaultFetcher) error

// WithHTTPClient sends the requests with client. Its redirect policy applies: it runs before
// the header is dropped and can read the previous URL. The fetch timeout and the size limit of
// the DefaultFetcher still do, and the Referer header is dropped from every request that leaves
// the client, so a redirect to another origin never carries the source's path or query. The
// transport of the client is trusted as the caller's own.
func WithHTTPClient(client *http.Client) FetcherOption {
	return func(f *DefaultFetcher) error {
		if isNil(client) {
			return errors.New("disposable: the HTTP client is nil")
		}
		f.client = client
		return nil
	}
}

// WithFetchTimeout bounds one HTTP request. The default is DefaultFetchTimeout.
func WithFetchTimeout(timeout time.Duration) FetcherOption {
	return func(f *DefaultFetcher) error {
		if timeout <= 0 {
			return fmt.Errorf("disposable: the fetch timeout %s is not positive", timeout)
		}
		f.timeout = timeout
		return nil
	}
}

// WithMaxBytes caps the size of one source. The default is DefaultMaxSourceBytes; a larger
// limit than MaxListBytes is refused, because the list could not be stored.
func WithMaxBytes(maxBytes int64) FetcherOption {
	return func(f *DefaultFetcher) error {
		if maxBytes <= 0 || maxBytes > MaxListBytes {
			return fmt.Errorf("disposable: the size limit %d is not between 1 and %d", maxBytes, MaxListBytes)
		}
		f.maxBytes = maxBytes
		return nil
	}
}

// NewDefaultFetcher returns PHP's DefaultFetcher with a timeout and a size limit.
func NewDefaultFetcher(opts ...FetcherOption) (*DefaultFetcher, error) {
	f := &DefaultFetcher{client: &http.Client{}, timeout: DefaultFetchTimeout, maxBytes: DefaultMaxSourceBytes}
	for _, opt := range opts {
		if opt == nil {
			continue
		}
		if err := opt(f); err != nil {
			return nil, err
		}
	}
	// The client is copied, so the caller's is not changed, and every request goes out
	// without a Referer, redirects included.
	client := *f.client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = noReferer{base: base}
	f.client = &client
	return f, nil
}

// noReferer drops the Referer header from every request, in any spelling of its name. Go sets it
// on a redirect from the previous URL's path and query, which can carry a token to another
// origin. The request is copied first, as the RoundTripper contract asks. A redirect policy
// given with WithHTTPClient runs before this, on the header Go generated for the redirect.
type noReferer struct{ base http.RoundTripper }

func (n noReferer) RoundTrip(request *http.Request) (*http.Response, error) {
	copied := request.Clone(request.Context())
	for name := range copied.Header {
		if strings.EqualFold(name, "Referer") {
			delete(copied.Header, name)
		}
	}
	return n.base.RoundTrip(copied)
}

// Fetch reads source, PHP's DefaultFetcher::handle, and returns the bytes: http and https URLs
// with a 2xx status, or a regular local file. PHP accepted any stream wrapper.
func (f *DefaultFetcher) Fetch(ctx context.Context, source string) ([]byte, error) {
	if source == "" {
		return nil, newFetchError(ErrUnsupportedSource, nil, "the source is empty")
	}
	if scheme, _, found := strings.Cut(source, "://"); found && !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return nil, newFetchError(ErrUnsupportedSource, nil, "only http and https URLs and local paths are supported")
	}
	if strings.Contains(source, "://") {
		ctx, cancel := context.WithTimeout(ctx, f.timeout)
		defer cancel()
		return f.fetchURL(ctx, source)
	}
	return f.fetchFile(source)
}

func (f *DefaultFetcher) fetchURL(ctx context.Context, source string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, newFetchError(ErrFetch, err, "the source is not a valid URL (%s)", transportText(err))
	}
	request.Header.Set("User-Agent", "laravel-go-disposable-domains/"+Version)
	response, err := f.client.Do(request)
	if err != nil {
		return nil, newFetchError(ErrFetch, err, "%s", transportText(err))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, newFetchError(ErrFetch, nil, "the server answered with status %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, f.maxBytes+1))
	if err != nil {
		return nil, newFetchError(ErrFetch, err, "the response could not be read (%s)", transportText(err))
	}
	return bounded(data, f.maxBytes)
}

func (f *DefaultFetcher) fetchFile(source string) ([]byte, error) {
	file, _, err := openRegular(source)
	if err != nil {
		return nil, newFetchError(ErrFetch, err, "the local file %s", fileText(err))
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, f.maxBytes+1))
	if err != nil {
		return nil, newFetchError(ErrFetch, err, "the local file could not be read")
	}
	return bounded(data, f.maxBytes)
}

// bounded rejects a source over maxBytes.
func bounded(data []byte, maxBytes int64) ([]byte, error) {
	if int64(len(data)) > maxBytes {
		return nil, newFetchError(ErrTooLarge, nil, "the source is over %d bytes", maxBytes)
	}
	return data, nil
}

// fetchError is every error the fetch path returns. It holds a sentinel for errors.Is, a text
// that never repeats a source, four answers about the cause and the other package sentinels the
// cause carried. The cause itself is not kept, so no formatter, errors.As or walk of the error
// tree can reach it.
type fetchError struct {
	sentinel   error
	text       string
	timedOut   bool
	canceled   bool
	notExist   bool
	permission bool
	also       []error // package sentinels of the cause apart from the sentinel
}

// Error is the sentinel's text, then what happened. Neither part repeats a source.
func (e *fetchError) Error() string { return e.sentinel.Error() + ": " + e.text }

// newFetchError builds the error from a cause, which is not kept.
func newFetchError(sentinel error, cause error, format string, args ...any) *fetchError {
	e := &fetchError{sentinel: sentinel, text: fmt.Sprintf(format, args...)}
	e.absorb(cause)
	return e
}

// absorb keeps the classifications and the package sentinels that err carries anywhere in its
// tree, joined errors and wrappers included.
func (e *fetchError) absorb(err error) {
	if err == nil {
		return
	}
	e.timedOut = e.timedOut || errors.Is(err, context.DeadlineExceeded) || isTimeout(err)
	e.canceled = e.canceled || errors.Is(err, context.Canceled)
	e.notExist = e.notExist || errors.Is(err, fs.ErrNotExist)
	e.permission = e.permission || errors.Is(err, fs.ErrPermission)
	for _, sentinel := range []error{ErrFetch, ErrTooLarge, ErrUnsupportedSource} {
		if sentinel != e.sentinel && errors.Is(err, sentinel) && !slices.Contains(e.also, sentinel) {
			e.also = append(e.also, sentinel)
		}
	}
}

// Unwrap returns the sentinel only: the cause stays out of the error tree.
func (e *fetchError) Unwrap() error { return e.sentinel }

// Is answers for the causes and the other package sentinels the error remembers, and for
// nothing else.
func (e *fetchError) Is(target error) bool {
	switch target {
	case context.DeadlineExceeded:
		return e.timedOut
	case context.Canceled:
		return e.canceled
	case fs.ErrNotExist:
		return e.notExist
	case fs.ErrPermission:
		return e.permission
	}
	return slices.Contains(e.also, target)
}

// walk visits err and everything below it once, through Unwrap.
func walk(err error, visit func(error)) {
	if err == nil {
		return
	}
	visit(err)
	switch err := err.(type) {
	case interface{ Unwrap() error }:
		walk(err.Unwrap(), visit)
	case interface{ Unwrap() []error }:
		for _, child := range err.Unwrap() {
			walk(child, visit)
		}
	}
}

// isTimeout reports whether any error in err's tree is a network error that timed out. Each
// node is read once, as a network error itself and through its own As method, apart from its
// causes: a chain of wrappers costs work linear in its length.
func isTimeout(err error) bool {
	timedOut := false
	walk(err, func(node error) {
		if netErr, ok := node.(net.Error); ok && netErr.Timeout() {
			timedOut = true
		}
		if as, ok := node.(interface{ As(any) bool }); ok {
			var netErr net.Error
			if as.As(&netErr) && netErr != nil && netErr.Timeout() {
				timedOut = true
			}
		}
	})
	return timedOut
}

// transportText names why a request failed, without the error's text, which holds the URL.
func transportText(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded), isTimeout(err):
		return "the request timed out"
	case errors.Is(err, context.Canceled):
		return "the request was canceled"
	}
	return "the request failed"
}

// fileText names why a local file could not be opened.
func fileText(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "does not exist"
	case errors.Is(err, fs.ErrPermission):
		return "cannot be read: permission denied"
	case errors.Is(err, errNotAFile):
		return "is not a regular file"
	}
	return "cannot be opened"
}

// fetchFailure is what Fetch reports for a fetcher's error. The DefaultFetcher's errors pass
// by their own text and sentinel, so a wrapper's text is dropped too. Any other error is
// replaced by its category: a custom fetcher's text may repeat its source. The classifications
// are read from the whole error, joined errors and wrappers included, and kept apart from the
// text: one of them is not lost because another comes first.
func fetchFailure(err error) *fetchError {
	var own *fetchError
	if errors.As(err, &own) {
		failure := *own
		failure.absorb(err)
		return &failure
	}
	sentinel, text := ErrFetch, "the fetch failed"
	switch {
	case errors.Is(err, ErrTooLarge):
		sentinel, text = ErrTooLarge, "the source is too large"
	case errors.Is(err, ErrUnsupportedSource):
		sentinel, text = ErrUnsupportedSource, "the source is unsupported"
	case errors.Is(err, context.DeadlineExceeded), isTimeout(err):
		text = "the fetch timed out"
	case errors.Is(err, context.Canceled):
		text = "the fetch was canceled"
	}
	return newFetchError(sentinel, err, "%s", text)
}

// Fetch reads every source in order and merges the lists as PHP's array_merge does: in order,
// duplicates kept. It writes nothing. No sources give ErrNoSources. A source that cannot be
// read, or does not hold a valid list, gives an error that names the source by its position and
// wraps a sentinel; it never repeats the source itself, whatever the fetcher's error said.
func (d *Domains) Fetch(ctx context.Context) ([]string, error) {
	if len(d.sources) == 0 {
		return nil, ErrNoSources
	}
	fetcher := d.fetcher
	if fetcher == nil {
		var err error
		if fetcher, err = NewDefaultFetcher(); err != nil {
			return nil, err
		}
	}
	var all []string
	total := 0
	for i, source := range d.sources {
		data, err := fetcher.Fetch(ctx, source)
		if err != nil {
			return nil, fmt.Errorf("disposable: source %d: %w", i+1, fetchFailure(err))
		}
		entries, err := parseBounded(data)
		if err != nil {
			return nil, fmt.Errorf("disposable: source %d: %w", i+1, err)
		}
		total += len(data)
		if total > MaxListBytes {
			return nil, fmt.Errorf("%w: the sources hold more than %d bytes together", ErrTooLarge, MaxListBytes)
		}
		all = append(all, entries...)
	}
	if len(all) == 0 {
		return nil, ErrEmptyList
	}
	return all, nil
}

// Update fetches the sources, then stores the merged list, installs it here and puts it in the
// cache: PHP's disposable:update without the console output. It returns the number of entries.
//
// A failure while fetching, or an invalid result, returns 0 and leaves the storage file, the
// cache and the list as they were. When the file is written but the cache cannot be updated, it
// returns the count and an error wrapping ErrCacheWrite: the list is saved and in use here, and
// other processes still read the previous cached list.
func (d *Domains) Update(ctx context.Context) (int, error) {
	entries, err := d.Fetch(ctx)
	if err != nil {
		return 0, err
	}
	data, err := encodeList(entries)
	if err != nil {
		return 0, err
	}
	if err := d.commit(ctx, entries, data); err != nil {
		return len(entries), err
	}
	return len(entries), nil
}

// Sources returns a copy of the sources Update fetches, PHP's config sources.
func (d *Domains) Sources() []string { return slices.Clone(d.sources) }
