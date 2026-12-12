package disposable

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/idna"
)

// These identities come from the matching contract. They pin mappings the
// scan below would otherwise share with the implementation.
func TestMatchingKeyIdentities(t *testing.T) {
	for _, test := range []struct {
		input   string
		key     []string
		parents []string
	}{
		{"MAIL。Example．", []string{"mail.example"}, []string{"example"}},
		{"bücher.example", []string{"xn--bcher-kva.example"}, []string{"example"}},
		{"bad_.İ.example", []string{"~bad_.i.example"}, []string{"xn--i-9bb.example", "example"}},
		{"x.example..", nil, nil},
		{strings.Repeat("İ", 60) + ".example", []string{"~" + strings.Repeat("i", 60) + ".example"}, []string{"example"}},
	} {
		if got := candidateKeys(test.input); !slices.Equal(got, test.key) {
			t.Errorf("candidate keys of %q = %q, want %q", test.input, got, test.key)
		}
		if got := entryKeys(test.input); !slices.Equal(got, test.key) {
			t.Errorf("entry keys of %q = %q, want %q", test.input, got, test.key)
		}
		if got := parentKeys(test.input); !slices.Equal(got, test.parents) {
			t.Errorf("parent keys of %q = %q, want %q", test.input, got, test.parents)
		}
	}
}

// The scan uses the IDNA tables but builds keys independently of the indexed
// implementation. A key records its kind separately from the spelling.
type scanKey struct {
	text     string
	rejected bool
}

var scanIDNA = idna.New(idna.MapForLookup(), idna.StrictDomainName(true),
	idna.ValidateLabels(true), idna.VerifyDNSLength(true), idna.BidiRule())

func scanIdentity(name string) (scanKey, bool) {
	const rootDots = ".。．｡"
	trimmed := strings.TrimRight(name, rootDots)
	if trimmed != name {
		// Exactly one root-dot rune is allowed.
		if len([]rune(name[len(trimmed):])) != 1 {
			return scanKey{}, false
		}
	}
	if trimmed == "" || len(trimmed) > 4096 {
		return scanKey{}, false
	}
	if ascii, err := scanIDNA.ToASCII(trimmed); err == nil && ascii != "" && !strings.HasSuffix(ascii, ".") {
		return scanKey{text: ascii}, true
	}
	text := strings.ToLower(trimmed)
	return scanKey{text: text, rejected: true}, len(text) <= 252
}

// scanMatches walks the list and each parent in turn. Parent labels of a
// rejected name are read from its original spelling.
func scanMatches(entries []string, domain string, includeSubdomains bool) bool {
	key, ok := scanIdentity(domain)
	if !ok {
		return false
	}
	keys := []scanKey{key}
	if includeSubdomains {
		parent := key.text
		if key.rejected {
			parent = strings.TrimRight(domain, ".。．｡")
		}
		for {
			_, rest, found := strings.Cut(parent, ".")
			if !found {
				break
			}
			if k, ok := scanIdentity(rest); ok {
				keys = append(keys, k)
			}
			parent = rest
		}
	}
	return slices.ContainsFunc(entries, func(entry string) bool {
		k, ok := scanIdentity(entry)
		return ok && slices.Contains(keys, k)
	})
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
		at := strings.LastIndex(email, "@")
		if at < 0 || at == len(email)-1 {
			if d.IsDisposable(ctx, email) {
				t.Fatalf("IsDisposable(%q) is true without a domain", email)
			}
			return
		}
		got := d.IsDisposable(ctx, email)
		if want := len(email) <= MaxEmailBytes && scanMatches(entries, email[at+1:], includeSubdomains); got != want {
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
			if k, ok := scanIdentity(host); !ok || k != (scanKey{text: "front.example"}) {
				want = scanMatches(entries, host, true)
			}
		}
		if got != want {
			t.Fatalf("IsDisposable with MX hosts %q and %q over %q = %v; the scan gives %v", host1, host2, entries, got, want)
		}
	})
}
