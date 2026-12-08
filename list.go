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
// Data that is not UTF-8, or that escapes a surrogate without its pair, is refused as PHP's
// json_decode refused it: Go's decoder would put U+FFFD in the entry without a word.
func Parse(data []byte) ([]string, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: not valid UTF-8", ErrInvalidList)
	}
	var domains []string
	if err := json.Unmarshal(data, &domains); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidList, err)
	}
	if hasUnpairedSurrogate(data) {
		return nil, fmt.Errorf("%w: an escaped surrogate has no pair", ErrInvalidList)
	}
	return checkEntries(domains)
}

// hasUnpairedSurrogate reports whether data, JSON the decoder accepted, escapes a UTF-16
// surrogate that has no pair. It reads the escapes as written, so an escaped U+FFFD, a paired
// surrogate and a backslash before "ud800" all pass.
func hasUnpairedSurrogate(data []byte) bool {
	inString := false
	for i := 0; i < len(data); i++ {
		switch c := data[i]; {
		case !inString:
			inString = c == '"'
		case c == '"':
			inString = false
		case c != '\\':
		case i+1 < len(data) && data[i+1] != 'u':
			i++ // another escaped character
		default:
			unit, ok := hex4(data[i+2:])
			if !ok {
				return false
			}
			i += 5
			switch {
			case unit >= 0xDC00 && unit <= 0xDFFF:
				return true // a low surrogate alone
			case unit >= 0xD800 && unit <= 0xDBFF:
				if len(data) < i+7 || data[i+1] != '\\' || data[i+2] != 'u' {
					return true
				}
				low, ok := hex4(data[i+3:])
				if !ok || low < 0xDC00 || low > 0xDFFF {
					return true
				}
				i += 6
			}
		}
	}
	return false
}

// hex4 reads four hexadecimal digits as one UTF-16 code unit.
func hex4(data []byte) (uint16, bool) {
	if len(data) < 4 {
		return 0, false
	}
	var unit uint16
	for _, c := range data[:4] {
		unit <<= 4
		switch {
		case c >= '0' && c <= '9':
			unit |= uint16(c - '0')
		case c >= 'a' && c <= 'f':
			unit |= uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			unit |= uint16(c-'A') + 10
		default:
			return 0, false
		}
	}
	return unit, true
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
	for i, entry := range entries {
		size += len(entry) + 2
		if i > 0 {
			size++ // the comma before this entry
		}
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
