package disposable_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"strings"
	"testing"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// A timeout anywhere in a joined error is found, whichever network error comes first, and a
// package sentinel joined to the default fetcher's own error is kept.
func TestJoinedErrorsKeepTimeoutsAndSentinels(t *testing.T) {
	plain := &net.DNSError{Err: "connection refused", Name: "lists.example"}
	timedOut := &net.DNSError{Err: "i/o timeout", Name: "lists.example", IsTimeout: true}
	defaultFetcher, err := disposable.NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	_, own := defaultFetcher.Fetch(context.Background(), filepath.Join(t.TempDir(), "missing.json"))
	for name, tt := range map[string]struct {
		cause    error
		contains string
		kept     []error
	}{
		"timeout after another network error": {errors.Join(plain, timedOut), "timed out", []error{context.DeadlineExceeded}},
		"size joined to the default's":        {errors.Join(own, fmt.Errorf("%w: 9 bytes", disposable.ErrTooLarge)), "does not exist", []error{disposable.ErrFetch, fs.ErrNotExist, disposable.ErrTooLarge}},
	} {
		t.Run(name, func(t *testing.T) {
			fetcher := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) { return nil, tt.cause })
			d, err := disposable.New(disposable.WithFetcher(fetcher))
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Fetch(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.contains) {
				t.Fatalf("Fetch error = %v, want %q", err, tt.contains)
			}
			for _, classification := range tt.kept {
				if !errors.Is(err, classification) {
					t.Errorf("errors.Is(err, %v) is false for %v", classification, err)
				}
			}
		})
	}
}

// Two of the default fetcher's own errors, joined, keep both sentinels, whichever comes first.
func TestJoinedDefaultErrorsKeepBothSentinels(t *testing.T) {
	defaultFetcher, err := disposable.NewDefaultFetcher()
	if err != nil {
		t.Fatal(err)
	}
	_, unsupported := defaultFetcher.Fetch(context.Background(), "")
	_, missing := defaultFetcher.Fetch(context.Background(), filepath.Join(t.TempDir(), "missing.json"))
	for name, cause := range map[string]error{
		"unsupported source first": errors.Join(unsupported, missing),
		"missing file first":       errors.Join(missing, unsupported),
	} {
		t.Run(name, func(t *testing.T) {
			fetcher := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) { return nil, cause })
			d, err := disposable.New(disposable.WithFetcher(fetcher))
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.Fetch(context.Background())
			if err == nil {
				t.Fatal("Fetch succeeded")
			}
			for _, classification := range []error{disposable.ErrFetch, disposable.ErrUnsupportedSource, fs.ErrNotExist} {
				if !errors.Is(err, classification) {
					t.Errorf("errors.Is(err, %v) is false for %v", classification, err)
				}
			}
		})
	}
}

// asTimeoutError offers a timed-out network error through As and not as its cause.
type asTimeoutError struct{}

func (asTimeoutError) Error() string { return "dial failed" }

func (asTimeoutError) As(target any) bool {
	if netErr, ok := target.(*net.Error); ok {
		*netErr = &net.DNSError{Err: "i/o timeout", Name: "lists.example", IsTimeout: true}
		return true
	}
	return false
}

// A timeout offered through As is kept as one offered as a cause.
func TestAsTimeoutIsKept(t *testing.T) {
	fetcher := disposable.FetcherFunc(func(context.Context, string) ([]byte, error) { return nil, asTimeoutError{} })
	d, err := disposable.New(disposable.WithFetcher(fetcher))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Fetch(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timed out") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Fetch error = %v, want the timeout kept", err)
	}
}
