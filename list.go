package disposable

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MaxListBytes is the largest list the package reads or writes: one source, the merged result of
// an update, the storage file and the cached value. The bundled list is about 2 MB, and a
// database cache stores the value in a mediumtext column.
const MaxListBytes = 8 << 20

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

// parseBounded is Parse for data of unknown size: a list over MaxListBytes is rejected before it
// is decoded.
func parseBounded(data []byte) ([]string, error) {
	if len(data) > MaxListBytes {
		return nil, fmt.Errorf("%w: %d bytes, the limit is %d", ErrTooLarge, len(data), MaxListBytes)
	}
	return Parse(data)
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

// encodeList validates entries and encodes them as PHP's json_encode writes them: a JSON array.
func encodeList(entries []string) ([]byte, error) {
	if _, err := checkEntries(entries); err != nil {
		return nil, err
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidList, err)
	}
	if len(data) > MaxListBytes {
		return nil, fmt.Errorf("%w: %d bytes, the limit is %d", ErrTooLarge, len(data), MaxListBytes)
	}
	return data, nil
}

// redactSource returns a source for an error message: a URL without its user information, so a
// token in the URL does not reach a log. Anything else is returned as it is.
func redactSource(source string) string {
	scheme, rest, found := strings.Cut(source, "://")
	if !found {
		return source
	}
	authority, remainder := rest, ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		authority, remainder = rest[:i], rest[i:]
	}
	if _, host, hasInfo := strings.CutLast(authority, "@"); hasInfo {
		return scheme + "://" + host + remainder
	}
	return source
}
