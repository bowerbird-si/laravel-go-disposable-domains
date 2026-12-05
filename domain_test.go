package disposable

import (
	"strings"
	"testing"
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

func TestMatchKey(t *testing.T) {
	tests := []struct {
		domain string
		want   string
	}{
		{domain: "Example.COM", want: "example.com"},
		{domain: "example.com.", want: "example.com"},
		// IDNA rejects these; PHP's Str::lower is what remains, so odd entries still match.
		{domain: "Foo_Bar.Example", want: "foo_bar.example"},
		{domain: "example.com..", want: "example.com."},
		{domain: "YOPMAIL。COM", want: "yopmail.com"},
		{domain: ".", want: ""},
		{domain: "", want: ""},
	}
	for _, tt := range tests {
		if got := matchKey(tt.domain); got != tt.want {
			t.Errorf("matchKey(%q) = %q; want %q", tt.domain, got, tt.want)
		}
	}
}

// listedBy reports whether one of the keys a domain is matched by is in a list of entries.
func listedBy(entries []string, domain string) bool {
	return newSnapshot(entries, nil).matches(candidateKeys(domain), false)
}

// emailDomain, candidateKeys and entryKeys take whatever an application receives. Fuzz them so
// no input panics, every key is free of upper-case ASCII letters, and a list holding the domain,
// as written or as PHP lower-cased it, always matches it.
func FuzzEmailDomain(f *testing.F) {
	for _, seed := range []string{`"a@b"@yopmail.com`, "user@ＹＯＰＭＡＩＬ.com", "user@yopmail。com", "user@скала-уфмс.рф", "example@gmail.com", "", "@", "a@", "@@", "a@b@c", "x@0", "x@example.com..", "x@[1.2.3.4]", "x@ï", "x@İ", "x@ﾝ", "x@\x00"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, email string) {
		domain, ok := emailDomain(email)
		if !ok {
			if domain != "" {
				t.Fatalf("emailDomain(%q) reports no domain and %q", email, domain)
			}
			return
		}
		keys := candidateKeys(domain)
		for _, key := range keys {
			for _, r := range key {
				if r >= 'A' && r <= 'Z' {
					t.Fatalf("emailDomain(%q) gives the key %q with an upper-case letter", email, key)
				}
			}
		}
		if len(keys) > 0 && (!listedBy([]string{strings.ToLower(domain)}, domain) || !listedBy([]string{domain}, domain)) {
			t.Fatalf("the domain %q of %q does not match a list holding that very domain", domain, email)
		}
	})
}
