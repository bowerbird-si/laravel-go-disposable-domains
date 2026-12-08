package disposable

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
)

// scanMatches is PHP's algorithm over the port's keys: the domain's key against every entry's
// key, exactly, and with subdomain matching the key of every part of the domain after a dot,
// as the domain is spelled, against every entry's key. It walks the list; the implementation
// uses a set and the keys of the parents.
func scanMatches(entries []string, domain string, includeSubdomains bool) bool {
	keys := candidateKeys(domain)
	for _, entry := range entries {
		for _, key := range keys {
			if slices.Contains(entryKeys(entry), key) {
				return true
			}
		}
		if !includeSubdomains || len(keys) == 0 {
			continue
		}
		name, ok := trimRootDot(domain)
		if !ok {
			continue
		}
		for i := range len(name) - 1 {
			if name[i] != '.' {
				continue
			}
			for _, key := range candidateKeys(name[i+1:]) {
				if slices.Contains(entryKeys(entry), key) {
					return true
				}
			}
		}
	}
	return false
}

// For any list and any address, IsDisposable equals the scan over the keys.
func FuzzIsDisposable(f *testing.F) {
	f.Add(`"a@b"@yopmail.com`, `["yopmail.com","mail.example","com",""]`, true)
	f.Add("user@a.b.mail.example", `["mail.example","b.mail.example"]`, false)
	f.Add("user@MAIL.example", `["mail.example","x..y","."]`, true)
	f.Add("user@x", `["x","y","x","X","x."]`, true)
	// A name IDNA rejects and an entry it accepts never match: separate identities.
	f.Add("user@bad_.ünïcøde.example", `["ünïcøde.example"]`, true)
	f.Add("user@İ.example", `["i.example","İ.example"]`, false)
	// The parent of a rejected name is the spelling as written, not its lower-case text.
	f.Add("user@bad_.İ.example", `["i.example"]`, true)
	f.Add("user@bad_.İ.example", `["İ.example"]`, true)
	f.Add("user@"+strings.Repeat("İ", 60)+".example", `["`+strings.Repeat("i", 60)+`.example"]`, true)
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
		if want := len(email) <= MaxEmailBytes && scanMatches(entries, domain, includeSubdomains); got != want {
			t.Fatalf("IsDisposable(%q) over %q with subdomains %v = %v; the scan gives %v", email, entries, includeSubdomains, got, want)
		}
		if loaded := d.Domains(ctx); !slices.Equal(loaded, entries) {
			t.Fatalf("Domains() = %q, want the stored entries %q", loaded, entries)
		}
	})
}

// FuzzMXHostKeys feeds whatever a resolver may return through the MX path: two host names of
// any shape. A match is the scan over each host, at a label boundary, and nothing panics.
func FuzzMXHostKeys(f *testing.F) {
	f.Add("MAIL.YOPMAIL.COM..", "mx.clean.example", `["yopmail.com"]`)
	f.Add(".", "", `["com"]`)
	f.Add("ＭＡＩＬ.yopmail.com", "a_b.example", `["mail.yopmail.com","a_b.example"]`)
	// A host equal to the email domain adds nothing: with it counted, the listed parent would.
	f.Add("front.example.", "x", `["example"]`)
	f.Add("bad_.İ.example", "", `["i.example"]`)
	f.Fuzz(func(t *testing.T, host1, host2, list string) {
		entries, err := Parse([]byte(list))
		if err != nil {
			t.Skip()
		}
		resolver := MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
			return []*net.MX{{Host: host1}, {Host: host2}}, nil
		})
		d, err := New(WithStoragePath(t.TempDir()+"/domains.json"), WithRefreshInterval(0), WithMXResolver(resolver))
		if err != nil {
			t.Fatal(err)
		}
		if err := d.commit(context.Background(), entries, []byte(list)); err != nil {
			t.Fatal(err)
		}
		got := d.IsDisposable(context.Background(), "x@front.example", CheckMX())
		// The email domain by itself, then each MX host at a label boundary. A host whose key
		// is the email domain's adds nothing, and a host over MaxEmailBytes is not read.
		want := scanMatches(entries, "front.example", false)
		for _, raw := range []string{host1, host2} {
			if want || len(raw) > MaxEmailBytes {
				continue
			}
			host := strings.TrimRight(raw, ".")
			if !slices.Contains(candidateKeys(host), "front.example") {
				want = scanMatches(entries, host, true)
			}
		}
		if got != want {
			t.Fatalf("IsDisposable with MX hosts %q and %q over %q = %v; the scan gives %v", host1, host2, entries, got, want)
		}
	})
}
