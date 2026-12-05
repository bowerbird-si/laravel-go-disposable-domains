package disposable

import (
	"errors"
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name   string
		data   string
		want   []string
		err    error
		exact  bool // the error is the sentinel itself, not wrapped with details
		banned bool // Parse must refuse the data although PHP accepted it
	}{
		{name: "list", data: `["a.com","b.com"]`, want: []string{"a.com", "b.com"}},
		{name: "one entry", data: `["a.com"]`, want: []string{"a.com"}},
		{name: "keeps order and duplicates like array_merge", data: `["b.com","a.com","b.com"]`, want: []string{"b.com", "a.com", "b.com"}},
		{name: "whitespace around the array", data: "\n [\"a.com\"] \n", want: []string{"a.com"}},
		{name: "empty array", data: `[]`, err: ErrEmptyList, exact: true, banned: true},
		{name: "empty entry", data: `["a.com",""]`, err: ErrInvalidList, banned: true},
		{name: "null entry", data: `[null,"x.example"]`, err: ErrInvalidList, banned: true},
		{name: "number entry", data: `[1,2]`, err: ErrInvalidList, banned: true},
		{name: "nested array", data: `[["a.com"]]`, err: ErrInvalidList, banned: true},
		{name: "object", data: `{"a":"yopmail.com"}`, err: ErrInvalidList, banned: true},
		{name: "string", data: `"a.com"`, err: ErrInvalidList, banned: true},
		{name: "not json", data: `not json`, err: ErrInvalidList, banned: true},
		{name: "empty input", data: ``, err: ErrInvalidList, banned: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse([]byte(tt.data))
			if !errors.Is(err, tt.err) {
				t.Fatalf("Parse(%q) error = %v, want %v", tt.data, err, tt.err)
			}
			if tt.err != nil {
				if tt.exact && err != tt.err {
					t.Errorf("Parse(%q) error = %q, want the sentinel unwrapped", tt.data, err)
				}
				if got != nil {
					t.Errorf("Parse(%q) returned %v with an error", tt.data, got)
				}
				return
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Parse(%q) = %q, want %q", tt.data, got, tt.want)
			}
		})
	}
}

// Parse is the entry point for every untrusted list: the bundled data, a storage file, a
// cached value and a fetched source. Fuzz it so no input panics or returns an invalid list.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{`[]`, `["a.com"]`, `[null]`, `{"a":1}`, `not json`, `["", ""]`, `[1e3]`, "[\"\\u0000\"]"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		domains, err := Parse(data)
		switch {
		case err != nil:
			if domains != nil {
				t.Fatalf("Parse returned %q with error %v", domains, err)
			}
			if !errors.Is(err, ErrInvalidList) && !errors.Is(err, ErrEmptyList) {
				t.Fatalf("Parse error %v is neither ErrInvalidList nor ErrEmptyList", err)
			}
		case len(domains) == 0:
			t.Fatal("Parse accepted a list without entries")
		default:
			for _, domain := range domains {
				if domain == "" {
					t.Fatal("Parse accepted an empty entry")
				}
			}
		}
	})
}
