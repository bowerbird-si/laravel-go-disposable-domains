package disposable

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/idna"
)

func TestEmailDomain(t *testing.T) {
	tests := []struct {
		email  string
		domain string
		ok     bool
	}{
		{email: "example@yopmail.com", domain: "yopmail.com", ok: true},
		{email: "example@gmail.com", domain: "gmail.com", ok: true},
		// PHP took the text after the first "@", so the quoted local part hid the domain.
		{email: `"a@b"@yopmail.com`, domain: "yopmail.com", ok: true},
		{email: "@yopmail.com", domain: "yopmail.com", ok: true},
		{email: "a@b@c", domain: "c", ok: true},
		{email: "example@", domain: "", ok: false},
		{email: "yopmail.com", domain: "", ok: false},
		{email: "", domain: "", ok: false},
		{email: "@", domain: "", ok: false},
		{email: "example@0", domain: "0", ok: true},
	}
	for _, tt := range tests {
		domain, ok := emailDomain(tt.email)
		if domain != tt.domain || ok != tt.ok {
			t.Errorf("emailDomain(%q) = %q, %v; want %q, %v", tt.email, domain, ok, tt.domain, tt.ok)
		}
	}
}

func TestNormalizeDomain(t *testing.T) {
	tests := []struct {
		name  string
		want  string
		valid bool
	}{
		{name: "example.com", want: "example.com", valid: true},
		{name: "EXAMPLE.com", want: "example.com", valid: true},
		{name: "example.com.", want: "example.com", valid: true},
		{name: "example.com。", want: "example.com", valid: true},
		{name: "example.com。。", want: "", valid: false},
		{name: "example.com..", want: "", valid: false},
		{name: "com", want: "com", valid: true},
		{name: "0", want: "0", valid: true},
		{name: "", want: "", valid: false},
		{name: ".", want: "", valid: false},
		{name: "..", want: "", valid: false},
		{name: "a..b", want: "", valid: false},
		{name: "-a.com", want: "", valid: false},
		{name: "a-.com", want: "", valid: false},
		{name: "a_b.example", want: "", valid: false},
		{name: "[1.2.3.4]", want: "", valid: false},
		{name: "a com", want: "", valid: false},
		{name: "a@b.com", want: "", valid: false},
		{name: "a\x00.com", want: "", valid: false},
		{name: "192.168.0.1", want: "192.168.0.1", valid: true},
		{name: strings.Repeat("a", 64) + ".com", want: "", valid: false},
		{name: strings.Repeat("a.", 127) + "com", want: "", valid: false},
		// Internationalised names, full-width letters and the ideographic full stop.
		{name: "ＹＯＰＭＡＩＬ.com", want: "yopmail.com", valid: true},
		{name: "yopmail。com", want: "yopmail.com", valid: true},
		{name: "yopmail｡com", want: "yopmail.com", valid: true},
		{name: "скала-уфмс.рф", want: "xn----7sba2bgi3agqk.xn--p1ai", valid: true},
		{name: "xn----7sba2bgi3agqk.xn--p1ai", want: "xn----7sba2bgi3agqk.xn--p1ai", valid: true},
		{name: "ünïcøde.example", want: "xn--ncde-5pa9cya.example", valid: true},
		{name: "中国。中国。", want: "xn--fiqs8s.xn--fiqs8s", valid: true},
		{name: "xn--", want: "", valid: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := normalizeDomain(tt.name)
			if got != tt.want || ok != tt.valid {
				t.Fatalf("normalizeDomain(%q) = %q, %v; want %q, %v", tt.name, got, ok, tt.want, tt.valid)
			}
		})
	}
}

func TestCandidateKeys(t *testing.T) {
	one := func(domain string) string {
		t.Helper()
		keys := candidateKeys(domain)
		if len(keys) != 1 {
			t.Fatalf("candidateKeys(%q) = %q, want one key", domain, keys)
		}
		return keys[0]
	}
	for _, tt := range []struct{ domain, want string }{
		{domain: "Example.COM", want: "example.com"},
		{domain: "example.com.", want: "example.com"},
		{domain: "YOPMAIL。COM", want: "yopmail.com"},
		// IDNA rejects these; their key is the lower-case text behind the fallback prefix, PHP's
		// Str::lower in a namespace of its own.
		{domain: "Foo_Bar.Example", want: "~foo_bar.example"},
		{domain: "a_b.example", want: "~a_b.example"},
	} {
		if got := one(tt.domain); got != tt.want {
			t.Errorf("candidateKeys(%q) = %q; want %q", tt.domain, got, tt.want)
		}
	}
	for _, empty := range []string{".", "", "..", "example.com.."} {
		if keys := candidateKeys(empty); len(keys) != 0 {
			t.Errorf("candidateKeys(%q) = %q, want none", empty, keys)
		}
	}
}

// Two different domain names never share a key. IDNA merges spellings of one name only, and a
// name it rejects keeps a key apart from every valid name, so a listed or whitelisted domain
// cannot reach another one.
func TestKeysKeepIdentitiesApart(t *testing.T) {
	// "İ" (U+0130) lower-cases to "i" with strings.ToLower, and IDNA gives it a label of its own.
	if a, b := candidateKeys("İ.example"), candidateKeys("i.example"); a[0] == b[0] {
		t.Fatalf("İ.example and i.example share the key %q", a[0])
	}
	for email, want := range map[string]bool{
		"x@İ.example": true, "x@i.example": false, // listing one does not list the other
	} {
		if got := listedBy([]string{"İ.example"}, strings.TrimPrefix(email, "x@")); got != want {
			t.Errorf("a list holding İ.example answers %v for %s, want %v", got, email, want)
		}
	}
	d := newDomain(t, []string{"İ.example", "i.example"}, "i.example")
	if !d.IsDisposable(context.Background(), "x@İ.example") || d.IsDisposable(context.Background(), "x@i.example") {
		t.Error("whitelisting i.example must remove i.example and nothing else")
	}
	d = newDomain(t, []string{"İ.example"}, "İ.example")
	if d.IsDisposable(context.Background(), "x@İ.example") {
		t.Error("whitelisting a domain in its own spelling did not remove it")
	}
}

// newDomain builds a service over a stored list and a whitelist.
func newDomain(t *testing.T, entries []string, whitelist ...string) *Domains {
	t.Helper()
	path := filepath.Join(t.TempDir(), "disposable_domains.json")
	if err := os.WriteFile(path, []byte(`["`+strings.Join(entries, `","`)+`"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := New(WithStoragePath(path), WithRefreshInterval(0), WithWhitelist(whitelist...))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// listedBy reports whether one of the keys a domain is matched by is in a list of entries.
func listedBy(entries []string, domain string) bool {
	return newSnapshot(entries, nil).matches(candidateKeys(domain), nil, false)
}

// emailDomain, candidateKeys and entryKeys take whatever an application receives. Fuzz them so
// no input panics, every key is free of upper-case ASCII letters, a valid name gets the ASCII
// form the standard UTS #46 lookup profile gives it, a list holding the domain as written
// always matches it, and two spellings share a key only when they are one identity.
func FuzzEmailDomain(f *testing.F) {
	for _, seed := range []string{`"a@b"@yopmail.com`, "user@ＹＯＰＭＡＩＬ.com", "user@yopmail。com", "user@скала-уфмс.рф", "example@gmail.com", "", "@", "a@", "@@", "a@b@c", "x@0", "x@example.com..", "x@[1.2.3.4]", "x@ï", "x@İ", "x@ﾝ", "x@i̇", "x@ß", "x@ﬁ", "x@\x00"} {
		f.Add(seed)
	}
	// Rejected names whose lower-case text is too long for a key: an invalid byte becomes a
	// three-byte replacement character, and U+023A a three-byte letter.
	f.Add("x@" + strings.Repeat("\xb7", 127))
	f.Add("x@" + strings.Repeat("\u023a", 120))
	// A rejected name whose lower-case text is a valid name of its own.
	f.Add("x@" + strings.Repeat("İ", 60) + ".example")
	f.Add("x@bad_.İ.example")
	f.Fuzz(func(t *testing.T, email string) {
		if len(email) > MaxEmailBytes {
			t.Skip() // The checks answer false without reading it.
		}
		domain, ok := emailDomain(email)
		if !ok {
			if domain != "" {
				t.Fatalf("emailDomain(%q) reports no domain and %q", email, domain)
			}
			return
		}
		keys := candidateKeys(domain)
		for _, key := range keys {
			if len(key) > MaxEntryBytes || key == fallbackPrefix {
				t.Fatalf("emailDomain(%q) gives the key %q, which is over MaxEntryBytes or holds no name", email, key)
			}
			for _, r := range key {
				if r >= 'A' && r <= 'Z' {
					t.Fatalf("emailDomain(%q) gives the key %q with an upper-case letter", email, key)
				}
			}
		}
		// An independent profile: where both accept the name, they must spell it the same.
		if ascii, ok := normalizeDomain(domain); ok {
			name, _ := trimRootDot(domain)
			if reference, err := idna.Lookup.ToASCII(name); err == nil && reference != ascii {
				t.Fatalf("normalizeDomain(%q) = %q; UTS #46 lookup gives %q", domain, ascii, reference)
			}
		}
		// A list holding the domain as written always matches it, as long as it has a key.
		if len(keys) > 0 && !listedBy([]string{domain}, domain) {
			t.Fatalf("the domain %q of %q does not match a list holding that very domain", domain, email)
		}
		// Two spellings share a key only when they are one identity: a valid name's ASCII form
		// matches the name, and a rejected name's lower-case text matches it only when that
		// text is rejected as well. Where the lower-case text is a valid name of its own, it
		// never does: sixty U+0130 are not sixty "i".
		if len(keys) > 0 && !strings.HasPrefix(keys[0], fallbackPrefix) && !listedBy([]string{keys[0]}, domain) {
			t.Fatalf("the ASCII form %q does not match a list holding the name %q", keys[0], domain)
		}
		if len(keys) > 0 && strings.HasPrefix(keys[0], fallbackPrefix) {
			lower := strings.TrimPrefix(keys[0], fallbackPrefix)
			if other := candidateKeys(lower); !slices.Equal(other, keys) && listedBy([]string{lower}, domain) {
				t.Fatalf("the rejected name %q matches a list holding %q, which has the key %q", domain, lower, other)
			}
		}
		// A list holding its lower-case text matches a valid name only when both spell it.
		if ascii, valid := normalizeDomain(domain); valid {
			lower := strings.ToLower(domain)
			if keys := candidateKeys(lower); len(keys) > 0 && keys[0] == ascii && !listedBy([]string{lower}, domain) {
				t.Fatalf("the lower-case spelling of %q does not match a list holding it", domain)
			}
		}
	})
}
