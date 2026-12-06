package disposable

import "errors"

// Errors the package returns. Each is wrapped with its cause and the source it concerns, so test
// with errors.Is.
var (
	// ErrInvalidList reports data that is not a JSON array of non-empty strings. PHP's
	// DefaultFetcher and getFromStorage accepted any JSON array, and stored entries such as null.
	ErrInvalidList = errors.New("disposable: the list is not a JSON array of non-empty strings")
	// ErrEmptyList reports a list without entries. PHP stored an empty list, after which every
	// address passed the check.
	ErrEmptyList = errors.New("disposable: the list is empty")
	// ErrNoSources reports an update without sources. PHP's disposable:update then wrote an empty
	// list and exited 0.
	ErrNoSources = errors.New("disposable: no sources are configured")
	// ErrNoStorage reports a save without a storage path.
	ErrNoStorage = errors.New("disposable: no storage path is configured")
	// ErrFetch reports a source that could not be read: a transport error or a status other than
	// 2xx. PHP: UnexpectedValueException('Failed to interpret the source URL (...)').
	ErrFetch = errors.New("disposable: fetching the source failed")
	// ErrUnsupportedSource reports an empty source, or one whose scheme is neither http, https nor
	// a local path. PHP: InvalidArgumentException('Source URL is null') for an empty source.
	ErrUnsupportedSource = errors.New("disposable: unsupported source")
	// ErrTooLarge reports a source, a stored list or a cached list over MaxListBytes, or a source
	// over the fetcher's own limit.
	ErrTooLarge = errors.New("disposable: the list is too large")
	// ErrCacheWrite reports a list that is saved but could not be put in the cache. The process
	// that saved it keeps the list and reads the storage file instead of the cache; other
	// processes read the previous cached list until an update reaches the cache.
	ErrCacheWrite = errors.New("disposable: the cache was not updated")
)
