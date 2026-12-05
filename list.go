package disposable

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Errors the package returns. Each is wrapped with details, so test with errors.Is.
var (
	// ErrInvalidList reports data that is not a JSON array of non-empty strings. PHP's
	// DefaultFetcher and getFromStorage accepted any JSON array, and stored entries such as null.
	ErrInvalidList = errors.New("disposable: the list is not a JSON array of non-empty strings")
	// ErrEmptyList reports a list without entries. PHP stored an empty list, after which every
	// address passed the check.
	ErrEmptyList = errors.New("disposable: the list is empty")
)

// Parse decodes a domain list: a JSON array of non-empty strings with at least one entry. PHP:
// json_decode($data, true) in DefaultFetcher::handle and DisposableDomains::getFromStorage, which
// checked less: any JSON array was accepted.
func Parse(data []byte) ([]string, error) {
	var domains []string
	if err := json.Unmarshal(data, &domains); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidList, err)
	}
	return checkEntries(domains)
}

// checkEntries validates a decoded list. It returns the list itself, never a copy.
func checkEntries(domains []string) ([]string, error) {
	for i, domain := range domains {
		if domain == "" {
			return nil, fmt.Errorf("%w: entry %d is empty", ErrInvalidList, i)
		}
	}
	if len(domains) == 0 {
		return nil, ErrEmptyList
	}
	return domains, nil
}
