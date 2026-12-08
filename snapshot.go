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

// matches reports whether one of keys is in the list or, when subdomains count, one of parents
// is. The keys of a domain and of its parents come from parentKeys and candidateKeys; the list
// is a set, so nothing walks it.
func (s *snapshot) matches(keys, parents []string, includeSubdomains bool) bool {
	if s.any(keys) {
		return true
	}
	return includeSubdomains && s.any(parents)
}

// any reports whether one of keys is in the list.
func (s *snapshot) any(keys []string) bool {
	for _, key := range keys {
		if _, ok := s.set[key]; ok {
			return true
		}
	}
	return false
}

// mxHost is an MX host with its key and the keys of the domains above it.
type mxHost struct {
	key     string
	parents []string
}

// mxHosts returns the MX hosts of domain, each once. Records the resolver returns are used even
// when it also returns an error.
func (d *Domains) mxHosts(ctx context.Context, domain string) []mxHost {
	select {
	case d.mxSlots <- struct{}{}:
		defer func() { <-d.mxSlots }()
	default:
		return nil // A lookup that cannot start fails open, as a lookup error does.
	}
	ctx, cancel := context.WithTimeout(ctx, d.mxTimeout)
	defer cancel()

	records, _ := d.mxResolver.LookupMX(ctx, domain) // A lookup error gives no hosts: PHP's dns_get_record returning false.
	var hosts []mxHost
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		// A host over MaxEmailBytes is no name a resolver returns for a name this short.
		if record == nil || len(record.Host) > MaxEmailBytes {
			continue
		}
		// PHP lower-cases the target and removes every trailing dot, which also drops the
		// null MX of RFC 7505, ".".
		host := strings.TrimRight(record.Host, ".")
		for _, key := range candidateKeys(host) {
			parents := parentKeys(host)
			// Two spellings of a rejected host can share a key and have different parents,
			// so a record is the same host as an earlier one only when both are the same.
			id := key + "\x00" + strings.Join(parents, "\x00")
			if _, duplicate := seen[id]; duplicate {
				continue
			}
			seen[id] = struct{}{}
			hosts = append(hosts, mxHost{key: key, parents: parents})
		}
	}
	return hosts
}
