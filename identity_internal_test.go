package disposable

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stored builds a service over a stored list, with no refresh, and the options on top.
func stored(t *testing.T, entries []string, opts ...Option) *Domains {
	t.Helper()
	path := filepath.Join(t.TempDir(), "disposable_domains.json")
	if err := os.WriteFile(path, []byte(`["`+strings.Join(entries, `","`)+`"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	d, err := New(append([]Option{WithStoragePath(path), WithRefreshInterval(0)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// The scenario of the security review: a label of sixty "İ" is over the DNS limit once IDNA
// encodes it, so IDNA rejects the name, while the lower-case text Go makes of it is sixty "i",
// a valid label. The rejected spelling has a key of its own: a whitelist entry in that
// spelling cannot remove the valid entry, and listing it does not list the valid name.
func TestRejectedSpellingCannotReachAValidName(t *testing.T) {
	rejected := strings.Repeat("İ", 60) + ".example"
	valid := strings.Repeat("i", 60) + ".example"
	if _, ok := normalizeDomain(rejected); ok {
		t.Fatal("IDNA accepts the rejected spelling; the test needs one it refuses")
	}
	if _, ok := normalizeDomain(valid); !ok {
		t.Fatal("IDNA rejects the valid spelling")
	}
	if a, b := candidateKeys(rejected)[0], candidateKeys(valid)[0]; a == b {
		t.Fatalf("both spellings share the key %q", a)
	}
	ctx := context.Background()
	for _, tt := range []struct {
		name       string
		entries    []string
		whitelist  []string
		subdomains bool
		domain     string
		disposable bool
	}{
		{"a whitelist entry in the rejected spelling keeps the valid entry", []string{valid}, []string{rejected}, false, valid, true},
		{"the valid entry does not list the rejected spelling", []string{valid}, nil, false, rejected, false},
		{"a whitelist entry in the valid spelling keeps the rejected entry", []string{rejected}, []string{valid}, false, rejected, true},
		{"the rejected entry does not list the valid spelling", []string{rejected}, nil, false, valid, false},
		{"a whitelist entry removes the entry in its own spelling", []string{valid, rejected}, []string{valid}, false, valid, false},
		{"a whitelist entry in the rejected spelling removes that entry only", []string{valid, rejected}, []string{rejected}, false, rejected, false},
		{"a listed parent still rejects the valid name", []string{valid}, []string{rejected}, true, "a." + valid, true},
	} {
		d := stored(t, tt.entries, WithWhitelist(tt.whitelist...), WithIncludeSubdomains(tt.subdomains))
		if got := d.IsDisposable(ctx, "x@"+tt.domain); got != tt.disposable {
			t.Errorf("%s: IsDisposable = %v, want %v", tt.name, got, tt.disposable)
		}
	}
}

// The bound is on the key, not on the entry as stored: a spelling that is long before IDNA
// maps it and short after it is indexed, and so is a name of 253 bytes with its root dot.
func TestEntryBoundIsOnTheKey(t *testing.T) {
	fullWidth := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			b.WriteRune(r + 0xFEE0)
		}
		return b.String()
	}
	name := strings.Repeat("a", 62) + "." + strings.Repeat("c", 40)
	raw := fullWidth(name) // 103 bytes, 309 before mapping
	longest := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(raw) <= MaxEntryBytes || len(longest) != MaxEntryBytes {
		t.Fatalf("the test needs a spelling over %d bytes and a name of exactly that length: %d, %d", MaxEntryBytes, len(raw), len(longest))
	}
	for entry, address := range map[string]string{name: raw, raw: name, longest: longest + ".", longest + ".": longest} {
		if !listedBy([]string{entry}, address) {
			t.Errorf("a list holding %q does not list %q", entry, address)
		}
		if got, want := entryKeys(entry), candidateKeys(address); !slices.Equal(got, want) {
			t.Errorf("entryKeys(%q) = %q, want the address's key %q", entry, got, want)
		}
	}
	d := stored(t, []string{raw, longest + "."})
	if !d.IsDisposable(context.Background(), "x@"+name) || !d.IsDisposable(context.Background(), "x@"+longest) {
		t.Error("a long spelling with a short ASCII form is not matched")
	}
}

// Unicode lower-casing can make a rejected name longer than any domain name. Such a name has
// no key: it is neither indexed nor matched, not even through a listed parent, and it stays in
// the list as stored.
func TestFallbackKeyBound(t *testing.T) {
	// "Ⱥ" (U+023A) is two bytes; its lower-case form is three.
	name := strings.Repeat("\u023a", 120) // 240 bytes, 360 once lower-cased
	if len(name) > MaxEntryBytes || len(strings.ToLower(name)) <= MaxEntryBytes {
		t.Fatal("the test needs a name that grows past MaxEntryBytes when lower-cased")
	}
	if keys := candidateKeys(name); len(keys) != 0 {
		t.Errorf("candidateKeys gives the key %q", keys[0])
	}
	entries := []string{name, "yopmail.com"}
	ctx := context.Background()
	d := stored(t, entries, WithIncludeSubdomains(true))
	if d.IsDisposable(ctx, "x@"+name) {
		t.Error("a name with no key is matched")
	}
	if d.IsDisposable(ctx, "x@"+name+".yopmail.com") {
		t.Error("a subdomain with no key is matched through its listed parent")
	}
	if got := d.Domains(ctx); !slices.Equal(got, entries) {
		t.Errorf("Domains() = %q, want the entries as stored", got)
	}
}

// PHP matched text, so with subdomain matching a listed parent also rejects a subdomain name
// that IDNA rejects, and a listed parent that IDNA rejects is found too.
func TestRejectedNameMatchesItsParentAsText(t *testing.T) {
	ctx := context.Background()
	for name, tt := range map[string]struct {
		entries []string
		email   string
	}{
		"valid parent, rejected subdomain": {[]string{"ünïcøde.example"}, "user@bad_.ünïcøde.example"},
		"rejected parent":                  {[]string{"a_b.example"}, "user@c.a_b.example"},
	} {
		if !stored(t, tt.entries, WithIncludeSubdomains(true)).IsDisposable(ctx, tt.email) {
			t.Errorf("%s: the listed parent does not reject %q", name, tt.email)
		}
		if stored(t, tt.entries).IsDisposable(ctx, tt.email) {
			t.Errorf("%s: the parent rejects %q without subdomain matching", name, tt.email)
		}
	}
}

// A rejected name finds its listed parent by the spelling as written. The parent of
// "bad_.İ.example" is "İ.example", a valid name of its own, and never "i.example", although Go
// lower-cases both to one text. An MX host is matched the same way.
func TestRejectedNameKeepsItsParentsIdentity(t *testing.T) {
	ctx := context.Background()
	for name, tt := range map[string]struct {
		entries    []string
		email      string
		disposable bool
	}{
		"the parent as written":              {[]string{"İ.example"}, "user@bad_.İ.example", true},
		"not the parent's lower-case twin":   {[]string{"i.example"}, "user@bad_.İ.example", false},
		"the twin is not the written parent": {[]string{"İ.example"}, "user@bad_.i.example", false},
		"the twin's own rejected subdomain":  {[]string{"i.example"}, "user@bad_.i.example", true},
	} {
		if got := stored(t, tt.entries, WithIncludeSubdomains(true)).IsDisposable(ctx, tt.email); got != tt.disposable {
			t.Errorf("%s: IsDisposable = %v, want %v", name, got, tt.disposable)
		}
	}
	for name, tt := range map[string]struct {
		entries    []string
		host       string
		disposable bool
	}{
		"the parent as written":            {[]string{"İ.example"}, "bad_.İ.example", true},
		"not the parent's lower-case twin": {[]string{"i.example"}, "bad_.İ.example", false},
	} {
		resolver := MXResolverFunc(func(context.Context, string) ([]*net.MX, error) { return []*net.MX{{Host: tt.host}}, nil })
		if got := stored(t, tt.entries, WithMXResolver(resolver)).IsDisposable(ctx, "user@front.example", CheckMX()); got != tt.disposable {
			t.Errorf("MX, %s: IsDisposable = %v, want %v", name, got, tt.disposable)
		}
	}
}
