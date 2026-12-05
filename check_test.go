package disposable_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// newList returns a Domains whose storage file holds entries, written directly so that nothing
// is loaded or published yet, with no cache and no refresh: every check loads that list once.
func newList(t *testing.T, entries []string, opts ...disposable.Option) *disposable.Domains {
	t.Helper()
	path := filepath.Join(t.TempDir(), "domains.json")
	d, err := disposable.New(append([]disposable.Option{
		disposable.WithStoragePath(path),
		disposable.WithRefreshInterval(0),
	}, opts...)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if entries != nil {
		data, err := json.Marshal(entries)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

var testList = []string{"yopmail.com", "mailinator.com", "mail.mailinator.com", "0-00.usa.cc", "xn----7sba2bgi3agqk.xn--p1ai", "foo"}

func TestIsDisposable(t *testing.T) {
	tests := []struct {
		name      string
		entries   []string
		email     string
		sub       bool
		whitelist []string
		want      bool
		php       bool // what PHP 3.0.1 answers; set when it differs
	}{
		{name: "listed", email: "example@yopmail.com", want: true},
		{name: "not listed", email: "example@gmail.com", want: false},
		{name: "upper-case domain", email: "example@YOPMAIL.COM", want: true},
		{name: "no local part", email: "@yopmail.com", want: true},
		{name: "nothing that resembles an email", email: "yopmail.com", want: false},
		{name: "empty domain", email: "example@", want: false},
		{name: "empty input", email: "", want: false},

		// The domain is taken after the last "@": PHP answered false.
		{name: "quoted local part", email: `"a@b"@yopmail.com`, want: true, php: false},

		// Internationalised spellings of listed domains: PHP answered false.
		{name: "full-width letters", email: "example@ＹＯＰＭＡＩＬ.com", want: true, php: false},
		{name: "ideographic full stop", email: "example@yopmail。com", want: true, php: false},
		{name: "unicode spelling of a punycode entry", email: "example@скала-уфмс.рф", want: true, php: false},
		{name: "punycode spelling", email: "example@xn----7sba2bgi3agqk.xn--p1ai", want: true},

		// The trailing root dot is removed: PHP answered false.
		{name: "trailing root dot", email: "example@yopmail.com.", want: true, php: false},
		{name: "ideographic trailing root dot", email: "example@yopmail.com。", want: true, php: false},

		// "0" is an ordinary domain: PHP returned false for it.
		{name: "zero domain", entries: []string{"0", "com"}, email: "x@0", want: true, php: false},

		// Comparison is string equality: PHP's loose in_array matched 1e3 with 1000.
		{name: "numeric strings do not match loosely", entries: []string{"1000", "0x1A"}, email: "x@1e3", want: false, php: true},
		{name: "numeric strings do not match loosely either way", entries: []string{"1e3"}, email: "x@1000.0", want: false, php: true},
		{name: "numeric strings match exactly", entries: []string{"1e3"}, email: "x@1E3", want: true},

		// A mixed-case entry in a source still matches: PHP compared entries as written.
		{name: "mixed-case entry", entries: []string{"Yopmail.COM"}, email: "x@yopmail.com", want: true, php: false},
		// An entry IDNA rejects matches as PHP did, by its lower-case text.
		{name: "entry with an underscore", entries: []string{"Mail_Relay.Example"}, email: "x@mail_relay.example", want: true},

		// Subdomains.
		{name: "listed subdomain", email: "example@mail.mailinator.com", want: true},
		{name: "subdomain off", email: "example@subdomain.mailinator.com", want: false},
		{name: "subdomain on", email: "example@subdomain.mailinator.com", sub: true, want: true},
		{name: "deep subdomain on", email: "example@a.subdomain.mailinator.com", sub: true, want: true},
		{name: "not a subdomain on", email: "example@subdomainmailinator.com", sub: true, want: false},
		{name: "public suffix listed on", entries: []string{"com"}, email: "example@gmail.com", sub: true, want: true},
		{name: "public suffix listed off", entries: []string{"com"}, email: "example@gmail.com", want: false},
		{name: "single label entry", entries: []string{"foo"}, email: "x@foo", want: true},

		// The whitelist.
		{name: "whitelisted", whitelist: []string{"yopmail.com"}, email: "example@yopmail.com", want: false},
		{name: "whitelist mixed case", whitelist: []string{"Yopmail.COM"}, email: "example@yopmail.com", want: false, php: true},
		{name: "whitelist parent still rejects a listed subdomain", whitelist: []string{"mailinator.com"}, email: "example@mail.mailinator.com", want: true},
		{name: "whitelist parent allows other subdomains", whitelist: []string{"mailinator.com"}, sub: true, email: "example@sub.mailinator.com", want: false},
		{name: "whitelist parent keeps the parent of a listed subdomain", whitelist: []string{"mailinator.com"}, sub: true, email: "example@a.mail.mailinator.com", want: true},
		{name: "whitelisted subdomain no longer covers its own subdomains", entries: []string{"mail.mailinator.com"}, whitelist: []string{"mail.mailinator.com"}, sub: true, email: "example@a.mail.mailinator.com", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := tt.entries
			if entries == nil {
				entries = testList
			}
			d := newList(t, entries, disposable.WithIncludeSubdomains(tt.sub), disposable.WithWhitelist(tt.whitelist...))
			ctx := context.Background()
			if got := d.IsDisposable(ctx, tt.email); got != tt.want {
				t.Errorf("IsDisposable(%q) = %v, want %v", tt.email, got, tt.want)
			}
			if got := d.IsNotDisposable(ctx, tt.email); got != !tt.want {
				t.Errorf("IsNotDisposable(%q) = %v, want %v", tt.email, got, !tt.want)
			}
			if got := d.IsIndisposable(ctx, tt.email); got != !tt.want {
				t.Errorf("IsIndisposable(%q) = %v, want %v", tt.email, got, !tt.want)
			}
		})
	}
}

// The bundled list is the one the PHP package ships.
func TestBundledList(t *testing.T) {
	d := newList(t, nil)
	ctx := context.Background()
	for email, want := range map[string]bool{
		"example@yopmail.com": true, "example@mailinator.com": true, "example@gmail.com": false,
		"example@subdomain.mailinator.com": false, `"a@b"@yopmail.com`: true,
	} {
		if got := d.IsDisposable(ctx, email); got != want {
			t.Errorf("bundled IsDisposable(%q) = %v, want %v", email, got, want)
		}
	}
	domains := d.Domains(ctx)
	if len(domains) != disposable.BundledEntries {
		t.Errorf("the bundled list has %d entries here, Bundled() has %d", len(domains), disposable.BundledEntries)
	}
	if !slices.Equal(domains, disposable.Bundled()) {
		t.Error("Domains() differs from Bundled() when no storage file exists")
	}
}

// Domains returns the entries as stored: order and duplicates kept, whitelisted ones removed.
func TestDomainsReturnsStoredEntries(t *testing.T) {
	entries := []string{"b.example", "a.example", "b.example", "keep.example"}
	d := newList(t, entries, disposable.WithWhitelist("a.example"))
	got := d.Domains(context.Background())
	want := []string{"b.example", "b.example", "keep.example"}
	if !slices.Equal(got, want) {
		t.Fatalf("Domains() = %q, want %q", got, want)
	}
	got[0] = "changed"
	if again := d.Domains(context.Background()); !slices.Equal(again, want) {
		t.Fatal("Domains() returned a slice a caller can change")
	}
}

// A storage path that is a directory holds no list: the bundled list is used and nothing is
// reported, as PHP's is_file check. FlushStorage leaves the directory alone.
func TestDirectoryAsStorageUsesBundledList(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "nested", "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := newList(t, nil, disposable.WithStoragePath(filepath.Join(dir, "nested")))
	if err := d.Bootstrap(context.Background()); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	if !d.IsDisposable(context.Background(), "x@yopmail.com") {
		t.Fatal("the bundled list is not in use")
	}
	if err := d.FlushStorage(); err != nil {
		t.Fatalf("FlushStorage: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nested", "keep")); err != nil {
		t.Fatalf("FlushStorage removed something below a directory: %v", err)
	}
}
