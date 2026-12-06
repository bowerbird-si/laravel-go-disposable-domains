package disposable

import (
	"context"
	"strings"
)

// snapshot is one loaded list: the entries as stored, without the whitelisted ones, and the
// keys they are matched by. It never changes once it is installed.
type snapshot struct {
	entries []string
	set     map[string]struct{}
	digest  [32]byte // SHA-256 of the bytes the list was read from; zero for a list built here
}

// newSnapshot indexes entries, leaving out the whitelisted ones. PHP removes them from the list
// with array_diff as it loads the storage file or the bundled list.
func newSnapshot(entries []string, blocked map[string]struct{}) *snapshot {
	s := &snapshot{set: make(map[string]struct{}, len(entries))}
	for _, entry := range entries {
		keys := entryKeys(entry)
		if len(keys) == 0 {
			// An entry such as "." can never match; it stays in the list as stored.
			s.entries = append(s.entries, entry)
			continue
		}
		whitelisted := false
		for _, key := range keys {
			if _, ok := blocked[key]; ok {
				whitelisted = true
			}
		}
		if whitelisted {
			continue
		}
		s.entries = append(s.entries, entry)
		for _, key := range keys {
			s.set[key] = struct{}{}
		}
	}
	return s
}

// listed reports whether key is in the list.
func (s *snapshot) listed(key string) bool {
	_, ok := s.set[key]
	return ok
}

// hasParent reports whether a domain above key is in the list: the part of key after any of
// its dots. That is PHP's str_ends_with($candidate, '.'.$root) over every listed root, without
// walking the list. For a fallback key the part after the dot is looked up as a valid name
// where it is one, since PHP matched text: a rejected label does not make the rest of the name
// rejected. Otherwise it is looked up as a fallback key.
func (s *snapshot) hasParent(key string) bool {
	raw, fallback := strings.CutPrefix(key, fallbackPrefix)
	// A parent longer than MaxEntryBytes is not in the set, because such an entry is not
	// indexed. Starting where the longest matching parent would bounds the work.
	for i := max(0, len(raw)-MaxEntryBytes-1); i < len(raw); i++ {
		if raw[i] != '.' {
			continue
		}
		parent := raw[i+1:]
		if fallback {
			if ascii, ok := normalizeDomain(parent); ok {
				parent = ascii
			} else {
				parent = fallbackPrefix + parent
			}
		}
		if _, ok := s.set[parent]; ok {
			return true
		}
	}
	return false
}

// matches reports whether one of keys is in the list, or, when subdomains count, has a parent
// in the list.
func (s *snapshot) matches(keys []string, includeSubdomains bool) bool {
	for _, key := range keys {
		if s.listed(key) || includeSubdomains && s.hasParent(key) {
			return true
		}
	}
	return false
}

// mxHostKeys returns the keys of the MX hosts of domain, each once. Records the resolver
// returns are used even when it also returns an error.
func (d *Domains) mxHostKeys(ctx context.Context, domain string) []string {
	select {
	case d.mxSlots <- struct{}{}:
		defer func() { <-d.mxSlots }()
	default:
		return nil // A lookup that cannot start fails open, as a lookup error does.
	}
	ctx, cancel := context.WithTimeout(ctx, d.mxTimeout)
	defer cancel()

	records, _ := d.mxResolver.LookupMX(ctx, domain) // A lookup error gives no hosts: PHP's dns_get_record returning false.
	var hosts []string
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		// A host over MaxEmailBytes is no name a resolver returns for a name this short.
		if record == nil || len(record.Host) > MaxEmailBytes {
			continue
		}
		// PHP lower-cases the target and removes every trailing dot, which also drops the
		// null MX of RFC 7505, ".".
		for _, key := range candidateKeys(strings.TrimRight(record.Host, ".")) {
			if _, duplicate := seen[key]; duplicate {
				continue
			}
			seen[key] = struct{}{}
			hosts = append(hosts, key)
		}
	}
	return hosts
}
