package disposable

import (
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// MaxListBytes is the largest list the package reads or writes: one source, the merged result of
// an update, the storage file and the cached value. The bundled list is about 2 MB, and a
// database cache stores the value in a mediumtext column.
const MaxListBytes = 8 << 20

// Parse decodes a domain list: a JSON array of non-empty strings with at least one entry. PHP:
// json_decode($data, true) in DefaultFetcher::handle and DisposableDomains::getFromStorage, which
// checked less: any JSON array was accepted. Parse does not bound the size of data; the
// package's own reads, of a source, the storage file and the cache, cap it at MaxListBytes first.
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

// checkEntries validates a decoded list. It returns the list itself, never a copy. An entry
// that is not valid UTF-8 is refused: the JSON encoding would replace the bad bytes, so the
// list in use would differ from the list stored.
func checkEntries(domains []string) ([]string, error) {
	for i, domain := range domains {
		switch {
		case domain == "":
			return nil, fmt.Errorf("%w: entry %d is empty", ErrInvalidList, i)
		case !utf8.ValidString(domain):
			return nil, fmt.Errorf("%w: entry %d is not valid UTF-8", ErrInvalidList, i)
		}
	}
	if len(domains) == 0 {
		return nil, ErrEmptyList
	}
	return domains, nil
}

// encodeList validates entries and encodes them as PHP's json_encode writes them: a JSON array.
// A list whose entries alone are over MaxListBytes is refused before anything is encoded.
func encodeList(entries []string) ([]byte, error) {
	if _, err := checkEntries(entries); err != nil {
		return nil, err
	}
	size := 2
	for _, entry := range entries {
		size += len(entry) + 3
	}
	if size > MaxListBytes {
		return nil, fmt.Errorf("%w: more than %d bytes, the limit is %d", ErrTooLarge, size, MaxListBytes)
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
