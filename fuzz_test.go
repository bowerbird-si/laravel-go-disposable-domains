package disposable

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
)

// scanMatches is PHP's algorithm over the port's keys: the domain's key against every entry's
// key, exactly and at a label boundary. It walks the list; the implementation uses a set and
// the parent labels. The part of a fallback key after a dot is compared as PHP compared text:
// as a valid name where it is one, otherwise as a fallback key.
func scanMatches(entries []string, keys []string, includeSubdomains bool) bool {
	for _, key := range keys {
		for _, entry := range entries {
			for _, entryKey := range entryKeys(entry) {
				if key == entryKey {
					return true
				}
				if !includeSubdomains {
					continue
				}
				text, fallback := strings.CutPrefix(key, fallbackPrefix)
				if !fallback {
					if strings.HasSuffix(key, "."+entryKey) {
						return true
					}
					continue
				}
				for i := range len(text) {
					if text[i] != '.' {
						continue
					}
					parent := text[i+1:]
					if ascii, ok := normalizeDomain(parent); ok {
						parent = ascii
					} else {
						parent = fallbackPrefix + parent
					}
					if parent == entryKey {
						return true
					}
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
		if want := len(email) <= MaxEmailBytes && scanMatches(entries, candidateKeys(domain), includeSubdomains); got != want {
			t.Fatalf("IsDisposable(%q) over %q with subdomains %v = %v; the scan gives %v", email, entries, includeSubdomains, got, want)
		}
		if loaded := d.Domains(ctx); !slices.Equal(loaded, entries) {
			t.Fatalf("Domains() = %q, want the stored entries %q", loaded, entries)
		}
	})
}

// FuzzMXHostKeys feeds whatever a resolver may return through the MX path: two host names of
// any shape. A match is the scan over the keys of those hosts, each at a label boundary, and
// nothing panics.
func FuzzMXHostKeys(f *testing.F) {
	f.Add("MAIL.YOPMAIL.COM..", "mx.clean.example", `["yopmail.com"]`)
	f.Add(".", "", `["com"]`)
	f.Add("ＭＡＩＬ.yopmail.com", "a_b.example", `["mail.yopmail.com","a_b.example"]`)
	f.Add("yopmail.com.", "x", `["yopmail.com"]`) // A host equal to the email domain adds nothing.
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
		want := scanMatches(entries, candidateKeys("front.example"), false)
		for _, host := range []string{host1, host2} {
			if want || len(host) > MaxEmailBytes {
				continue
			}
			keys := candidateKeys(strings.TrimRight(host, "."))
			if !slices.Contains(keys, "front.example") {
				want = scanMatches(entries, keys, true)
			}
		}
		if got != want {
			t.Fatalf("IsDisposable with MX hosts %q and %q over %q = %v; the scan gives %v", host1, host2, entries, got, want)
		}
	})
}
