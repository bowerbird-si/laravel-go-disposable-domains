package disposable

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

// Go's decoder replaces an invalid byte and an unpaired surrogate with U+FFFD. PHP's json_decode
// refused both, and so does Parse: a list is what its source wrote, or it is not a list.
func TestParseRefusesWhatTheDecoderWouldReplace(t *testing.T) {
	for name, data := range map[string][]byte{
		"invalid byte":       []byte("[\"a\xffb.example\"]"),
		"unpaired surrogate": []byte(`["\ud800"]`),
	} {
		if _, err := Parse(data); !errors.Is(err, ErrInvalidList) {
			t.Errorf("%s: Parse = %v, want ErrInvalidList", name, err)
		}
	}
	// A literal U+FFFD is a character of its own, and stays.
	if domains, err := Parse([]byte("[\"\ufffd.example\"]")); err != nil || len(domains) != 1 || domains[0] != "\ufffd.example" {
		t.Errorf("Parse = %q, %v, want the entry as written", domains, err)
	}
}

// A list whose encoding is exactly MaxListBytes is the largest list that is stored.
func TestLargestListIsStored(t *testing.T) {
	entry := strings.Repeat("a", MaxListBytes-4)
	data, err := encodeList([]string{entry})
	if err != nil || len(data) != MaxListBytes {
		t.Fatalf("encodeList gave %d bytes and %v, want exactly %d", len(data), err, MaxListBytes)
	}
	if _, err := encodeList([]string{entry + "a"}); !errors.Is(err, ErrTooLarge) {
		t.Errorf("encodeList = %v for a list over the limit, want ErrTooLarge", err)
	}
}

// Two MX records can share a key and have different parents: two spellings of a rejected host.
// The order of the records does not change the verdict.
func TestMXRecordOrderDoesNotChangeTheVerdict(t *testing.T) {
	ctx := context.Background()
	for name, records := range map[string][]string{
		"lower-case twin first": {"bad_.i.example", "bad_.İ.example"},
		"written parent first":  {"bad_.İ.example", "bad_.i.example"},
	} {
		resolver := MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
			hosts := make([]*net.MX, 0, len(records))
			for _, host := range records {
				hosts = append(hosts, &net.MX{Host: host})
			}
			return hosts, nil
		})
		if !stored(t, []string{"İ.example"}, WithMXResolver(resolver)).IsDisposable(ctx, "x@front.example", CheckMX()) {
			t.Errorf("%s: the listed parent of the second record is not found", name)
		}
	}
}

// The scanner reads the escapes as written: an escaped U+FFFD, a paired surrogate and a
// backslash before "ud800" are fine, and a surrogate without its pair is not, wherever it is.
func TestParseReadsEscapesAsWritten(t *testing.T) {
	for name, tt := range map[string]struct {
		data  string
		valid bool
	}{
		"escaped U+FFFD":                   {`["\ufffd.example"]`, true},
		"paired surrogates":                {`["\ud83d\ude00.example"]`, true},
		"a backslash before ud800":         {`["\\ud800.example"]`, true},
		"escaped U+FFFD beside a lone one": {`["\ufffd.example","\ud800.example"]`, false},
		"high surrogate then a character":  {`["\ud800A.example"]`, false},
	} {
		if _, err := Parse([]byte(tt.data)); (err == nil) != tt.valid {
			t.Errorf("%s: Parse = %v, valid %v", name, err, tt.valid)
		}
	}
}

// countingError counts how often it is unwound.
type countingError struct {
	err     error
	unwraps *int
}

func (c countingError) Error() string { return c.err.Error() }

func (c countingError) Unwrap() error {
	*c.unwraps++
	return c.err
}

// A long chain of wrappers is read a constant number of times, not once per wrapper.
func TestFetchErrorWorkIsLinearInTheWrappers(t *testing.T) {
	unwraps := 0
	var chain error = &net.DNSError{Err: "connection refused", Name: "lists.example"}
	for range 128 {
		chain = countingError{err: chain, unwraps: &unwraps}
	}
	d, err := New(WithFetcher(FetcherFunc(func(context.Context, string) ([]byte, error) { return nil, chain })))
	if err != nil {
		t.Fatal(err)
	}
	unwraps = 0
	if _, err := d.Fetch(context.Background()); err == nil {
		t.Fatal("Fetch succeeded")
	}
	// A handful of passes over the chain, one per classification, is linear work.
	if unwraps > 16*128 {
		t.Fatalf("reading a chain of 128 wrappers took %d unwraps", unwraps)
	}
}
