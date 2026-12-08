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
