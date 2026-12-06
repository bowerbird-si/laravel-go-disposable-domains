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
// A Fetcher's own errors may repeat its source: name sources by their position in the error
// text instead, as Fetch does, because a source URL can carry credentials or a token.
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
// Its errors never repeat a source: the text of a network error holds the URL with any user
// information and query, and an HTTP status line holds the server's own text. An error names
// the category and keeps its cause for errors.Is.
type DefaultFetcher struct {
	client   *http.Client
	timeout  time.Duration
	maxBytes int64
}

// FetcherOption configures NewDefaultFetcher.
type FetcherOption func(*DefaultFetcher) error

// WithHTTPClient sends the requests with client. Its redirect policy applies; the fetch timeout
// and the size limit of the DefaultFetcher still do.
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
	return f, nil
}

// Fetch reads source, PHP's DefaultFetcher::handle, and returns the bytes: http and https URLs
// with a 2xx status, or a regular local file. PHP accepted any stream wrapper.
func (f *DefaultFetcher) Fetch(ctx context.Context, source string) ([]byte, error) {
	if source == "" {
		return nil, fmt.Errorf("%w: the source is empty", ErrUnsupportedSource)
	}
	if scheme, _, found := strings.Cut(source, "://"); found && !strings.EqualFold(scheme, "http") && !strings.EqualFold(scheme, "https") {
		return nil, fmt.Errorf("%w: only http and https URLs and local paths are supported", ErrUnsupportedSource)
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
		return nil, fmt.Errorf("%w: the source is not a valid URL: %w", ErrFetch, transport(err))
	}
	request.Header.Set("User-Agent", "laravel-go-disposable-domains/"+Version)
	response, err := f.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFetch, transport(err))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("%w: the server answered with status %d", ErrFetch, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, f.maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFetch, transport(err))
	}
	return bounded(data, f.maxBytes)
}

func (f *DefaultFetcher) fetchFile(source string) ([]byte, error) {
	file, _, err := openRegular(source)
	if err != nil {
		return nil, fmt.Errorf("%w: the local file %w", ErrFetch, fileProblem(err))
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, f.maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: the local file could not be read: %w", ErrFetch, describe(err, "the local file could not be read"))
	}
	return bounded(data, f.maxBytes)
}

// bounded rejects a source over maxBytes.
func bounded(data []byte, maxBytes int64) ([]byte, error) {
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: the source is over %d bytes", ErrTooLarge, maxBytes)
	}
	return data, nil
}

// transport describes why a request failed without repeating the error's text, which holds
// the URL.
func transport(err error) error {
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return describe(err, "the request timed out")
	case errors.Is(err, context.Canceled):
		return describe(err, "the request was canceled")
	}
	return describe(err, "the request failed")
}

// fileProblem describes why a local file could not be opened.
func fileProblem(err error) error {
	var text string
	switch {
	case errors.Is(err, fs.ErrNotExist):
		text = "does not exist"
	case errors.Is(err, fs.ErrPermission):
		text = "cannot be read: permission denied"
	case errors.Is(err, errNotAFile):
		text = "is not a regular file"
	default:
		text = "cannot be opened"
	}
	return describe(err, text)
}

// describe returns err with another text. The cause stays reachable for errors.Is and
// errors.As, but no formatter prints it.
func describe(err error, text string) error {
	return described{err: err, text: text}
}

type described struct {
	err  error
	text string
}

func (d described) Error() string { return d.text }

func (d described) Unwrap() error { return d.err }

// Fetch reads every source in order and merges the lists as PHP's array_merge does: in order,
// duplicates kept. It writes nothing. No sources give ErrNoSources. A source that cannot be
// read, or does not hold a valid list, gives an error that names the source by its position
// and wraps the cause; it never repeats the source itself.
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
			return nil, fmt.Errorf("disposable: source %d: %w", i+1, err)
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
