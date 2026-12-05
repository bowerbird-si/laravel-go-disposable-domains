package disposable

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

// DefaultFetchTimeout bounds one fetch of the DefaultFetcher. PHP's file_get_contents had the
// default socket timeout of 60 seconds.
const DefaultFetchTimeout = 30 * time.Second

// DefaultMaxSourceBytes is the largest source the DefaultFetcher reads.
const DefaultMaxSourceBytes int64 = MaxListBytes

// Fetcher reads one source, PHP's Contracts\Fetcher::handle($url). It returns the raw bytes;
// the package parses and checks them, so a Fetcher never decides what a valid list is.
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
// satisfies it. The name is the email domain in its ASCII form.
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
		if client == nil {
			return errors.New("disposable: the HTTP client is nil")
		}
		f.client = client
		return nil
	}
}

// WithFetchTimeout bounds one fetch. The default is DefaultFetchTimeout.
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
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedSource, redactSource(source))
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	if strings.Contains(source, "://") {
		return f.fetchURL(ctx, source)
	}
	return f.fetchFile(source)
}

func (f *DefaultFetcher) fetchURL(ctx context.Context, source string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrFetch, redactSource(source), err)
	}
	request.Header.Set("User-Agent", "laravel-go-disposable-domains/"+Version)
	response, err := f.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrFetch, redactSource(source), err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("%w: %s answered %s", ErrFetch, redactSource(source), response.Status)
	}
	return readBounded(response.Body, f.maxBytes, source)
}

func (f *DefaultFetcher) fetchFile(source string) ([]byte, error) {
	file, err := os.Open(source)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrFetch, source, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrFetch, source, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrFetch, source)
	}
	return readBounded(file, f.maxBytes, source)
}

func readBounded(reader io.Reader, maxBytes int64, source string) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrFetch, redactSource(source), err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, redactSource(source), maxBytes)
	}
	return data, nil
}

// Fetch reads every source in order and merges the lists as PHP's array_merge does: in order,
// duplicates kept. It writes nothing. No sources give ErrNoSources; a source that cannot be
// read or does not hold a valid list gives an error wrapping the cause.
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
	for _, source := range d.sources {
		data, err := fetcher.Fetch(ctx, source)
		if err != nil {
			return nil, fmt.Errorf("disposable: source %s: %w", redactSource(source), err)
		}
		entries, err := parseBounded(data)
		if err != nil {
			return nil, fmt.Errorf("disposable: source %s: %w", redactSource(source), err)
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
// returns the count and an error wrapping ErrCacheWrite.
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
