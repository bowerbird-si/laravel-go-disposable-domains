package disposable

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// phpMatches is PHP's own answer for a lower-cased domain: in_array over the entries as
// written, then a suffix at a label boundary when subdomains count.
func phpMatches(entries []string, lower string, includeSubdomains bool) bool {
	for _, entry := range entries {
		if lower == entry || includeSubdomains && strings.HasSuffix(lower, "."+entry) {
			return true
		}
	}
	return false
}

// scanMatches is PHP's algorithm in the port's keys: every candidate key against every key of
// every entry, exactly and at a label boundary. It walks the list; the implementation uses a set
// and the parent labels.
func scanMatches(entries []string, keys []string, includeSubdomains bool) bool {
	for _, key := range keys {
		for _, entry := range entries {
			for _, entryKey := range entryKeys(entry) {
				if key == entryKey || includeSubdomains && strings.HasSuffix(key, "."+entryKey) {
					return true
				}
			}
		}
	}
	return false
}

// For any list and any address, IsDisposable equals the scan over the keys, and it is never
// weaker than PHP: whatever PHP's own algorithm reports is reported.
func FuzzIsDisposable(f *testing.F) {
	f.Add(`"a@b"@yopmail.com`, `["yopmail.com","mail.example","com",""]`, true)
	f.Add("user@a.b.mail.example", `["mail.example","b.mail.example"]`, false)
	f.Add("user@MAIL.example", `["mail.example","x..y","."]`, true)
	f.Add("user@x", `["x","y","x","X","x."]`, true)
	f.Add("user@bad_.ünïcøde.example", `["ünïcøde.example"]`, true)
	f.Fuzz(func(t *testing.T, email, list string, includeSubdomains bool) {
		entries, err := Parse([]byte(list))
		if err != nil {
			t.Skip()
		}
		d, err := New(WithIncludeSubdomains(includeSubdomains), WithStoragePath(t.TempDir()+"/domains.json"), WithRefreshInterval(0))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.commit(context.Background(), entries, []byte(list)); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		domain, ok := emailDomain(email)
		if !ok {
			if d.IsDisposable(ctx, email) {
				t.Fatalf("IsDisposable(%q) is true without a domain", email)
			}
			return
		}
		got := d.IsDisposable(ctx, email)
		if want := scanMatches(entries, candidateKeys(domain), includeSubdomains); got != want {
			t.Fatalf("IsDisposable(%q) over %q with subdomains %v = %v; the scan gives %v", email, entries, includeSubdomains, got, want)
		}
		if php := phpMatches(entries, strings.ToLower(domain), includeSubdomains); php && !got {
			t.Fatalf("IsDisposable(%q) over %q with subdomains %v is %v; PHP answers true", email, entries, includeSubdomains, got)
		}
		if loaded := d.Domains(ctx); !slices.Equal(loaded, entries) {
			t.Fatalf("Domains() = %q, want the stored entries %q", loaded, entries)
		}
	})
}
