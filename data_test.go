package disposable

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"testing"
)

// The bundled list is generated, never edited: the embedded bytes must still match the
// provenance data.go records.
func TestBundledMatchesProvenance(t *testing.T) {
	sum := sha256.Sum256([]byte(bundledJSON))
	if got := hex.EncodeToString(sum[:]); got != BundledSHA256 {
		t.Fatalf("data/domains.json hashes to %s, data.go records %s: regenerate both with scripts/update-domains.sh", got, BundledSHA256)
	}
	if len(bundled()) != BundledEntries {
		t.Fatalf("the bundled list has %d entries, data.go records %d", len(bundled()), BundledEntries)
	}
	if !slices.IsSorted(bundled()) {
		t.Fatal("the bundled list is not sorted")
	}
}

// Every bundled entry is a lower-case domain name, as scripts/update-domains.sh checks.
func TestBundledEntriesAreDomains(t *testing.T) {
	name := regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	seen := make(map[string]struct{}, len(bundled()))
	for _, domain := range bundled() {
		if len(domain) > 253 || !name.MatchString(domain) {
			t.Fatalf("not a domain name: %q", domain)
		}
		if _, duplicate := seen[domain]; duplicate {
			t.Fatalf("duplicate entry %q", domain)
		}
		seen[domain] = struct{}{}
	}
}

// Bundled returns a copy: a caller cannot change the list other callers see.
func TestBundledReturnsACopy(t *testing.T) {
	first := Bundled()
	first[0] = "changed.example"
	if second := Bundled(); second[0] == "changed.example" {
		t.Fatal("Bundled() shares its slice with callers")
	}
}
