package disposable_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	disposable "github.com/bowerbird-si/laravel-go-disposable-domains"
)

// mxRecording returns a stub resolver that answers per domain and counts its calls.
func mxRecording(records map[string][]*net.MX) (disposable.MXResolverFunc, *atomic.Int32) {
	var calls atomic.Int32
	resolver := disposable.MXResolverFunc(func(_ context.Context, name string) ([]*net.MX, error) {
		calls.Add(1)
		// The service asks for the absolute name, with its root dot.
		return records[strings.TrimSuffix(name, ".")], nil
	})
	return resolver, &calls
}

func TestCheckMX(t *testing.T) {
	tests := []struct {
		name      string
		entries   []string
		whitelist []string
		sub       bool
		email     string
		host      string // the MX host of the email domain
		records   []*net.MX
		want      bool
		direct    bool // the email domain matches by itself, so there is no lookup
	}{
		{name: "host under a listed root", email: "u@front.example", host: "mx.yopmail.com.", want: true},
		{name: "listed host exactly", email: "u@front.example", host: "mailinator.com.", want: true},
		{name: "host under a listed root, subdomains off", email: "u@front.example", host: "mx.mailinator.com", want: true},
		{name: "unlisted host", email: "u@front.example", host: "mx.gmail.com", want: false},
		{name: "host under a listed subdomain", email: "u@front.example", host: "a.mail.mailinator.com", want: true},
		{name: "host only shares a prefix", email: "u@front.example", host: "notmailinator.com", want: false},
		{name: "null MX", email: "u@front.example", host: ".", want: false},
		{name: "mixed case and every trailing dot removed", email: "u@front.example", host: "Mail.Mailinator.COM..", want: true},
		{name: "records in order, unlisted ones between", email: "u@front.example", records: []*net.MX{{Host: "a.gmail.com"}, {Host: "mail.yopmail.com"}, {Host: "mail.yopmail.com"}}, want: true},
		{name: "whitelisted email domain still has its hosts checked", entries: []string{"front.example", "mailinator.com"}, whitelist: []string{"front.example"}, email: "u@front.example", host: "mailinator.com", want: true},
		{name: "host under a whitelisted root", whitelist: []string{"mailinator.com"}, email: "u@front.example", host: "mx.mailinator.com", want: false},
		{name: "whitelisted host exactly", whitelist: []string{"mailinator.com"}, email: "u@front.example", host: "MAILINATOR.COM.", want: false},
		// PHP drops a host equal to the email domain from the candidates.
		{name: "host is the email domain, subdomains off", entries: []string{"mailinator.com"}, email: "u@sub.mailinator.com", host: "sub.mailinator.com", want: false},
		{name: "host is the email domain, subdomains on", entries: []string{"mailinator.com"}, email: "u@sub.mailinator.com", host: "sub.mailinator.com", sub: true, want: true, direct: true},
		{name: "full-width host", email: "u@front.example", host: "mail.ＭＡＩＬＩＮＡＴＯＲ.com", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := tt.entries
			if entries == nil {
				entries = testList
			}
			records := tt.records
			if records == nil {
				records = []*net.MX{{Host: tt.host}}
			}
			resolver, calls := mxRecording(map[string][]*net.MX{"front.example": records, "sub.mailinator.com": records})
			d := newList(t, entries,
				disposable.WithIncludeSubdomains(tt.sub),
				disposable.WithWhitelist(tt.whitelist...),
				disposable.WithMXResolver(resolver))
			ctx := context.Background()
			if got := d.IsDisposable(ctx, tt.email, disposable.CheckMX()); got != tt.want {
				t.Errorf("IsDisposable(%q, CheckMX) = %v, want %v", tt.email, got, tt.want)
			}
			wantCalls, wantPlain := int32(1), false
			if tt.direct {
				// A listed domain is decided without an MX lookup.
				wantCalls, wantPlain = 0, true
			}
			if calls.Load() != wantCalls {
				t.Errorf("the resolver ran %d times, want %d", calls.Load(), wantCalls)
			}
			if got := d.IsDisposable(ctx, tt.email); got != wantPlain {
				t.Errorf("IsDisposable(%q) without CheckMX = %v, want %v", tt.email, got, wantPlain)
			}
		})
	}
}

// A listed email domain is reported without an MX lookup, and a domain that is not a domain
// name gets none.
func TestCheckMXSkipsTheLookup(t *testing.T) {
	resolver, calls := mxRecording(map[string][]*net.MX{})
	d := newList(t, testList, disposable.WithMXResolver(resolver))
	ctx := context.Background()
	if !d.IsDisposable(ctx, "u@yopmail.com", disposable.CheckMX()) {
		t.Fatal("a listed domain is not disposable")
	}
	if d.IsDisposable(ctx, "u@bad_.example", disposable.CheckMX()) {
		t.Fatal("a domain IDNA rejects is disposable")
	}
	if calls.Load() != 0 {
		t.Fatalf("the resolver ran %d times, want never", calls.Load())
	}
}

// The resolver receives the email domain in its ASCII form, as PHP passed it lower-cased.
func TestCheckMXResolverSeesASCIIName(t *testing.T) {
	var seen []string
	resolver := disposable.MXResolverFunc(func(_ context.Context, name string) ([]*net.MX, error) {
		seen = append(seen, name)
		return nil, nil
	})
	d := newList(t, testList, disposable.WithMXResolver(resolver))
	for _, email := range []string{"U@Front.Example", "u@front.example。", "u@BÜCHER.Example"} {
		d.IsDisposable(context.Background(), email, disposable.CheckMX())
	}
	if want := []string{"front.example.", "front.example.", "xn--bcher-kva.example."}; !slices.Equal(seen, want) {
		t.Fatalf("the resolver saw %q, want %q", seen, want)
	}
}

// A lookup error gives no hosts, as PHP's dns_get_record returning false; records returned with
// an error are still used.
func TestCheckMXFailsOpen(t *testing.T) {
	down := errors.New("dns is down")
	d := newList(t, testList, disposable.WithMXResolver(disposable.MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
		return nil, down
	})))
	if d.IsDisposable(context.Background(), "u@front.example", disposable.CheckMX()) {
		t.Fatal("a failed lookup made the domain disposable")
	}
	d = newList(t, testList, disposable.WithMXResolver(disposable.MXResolverFunc(func(context.Context, string) ([]*net.MX, error) {
		return []*net.MX{{Host: "mx.yopmail.com"}}, down
	})))
	if !d.IsDisposable(context.Background(), "u@front.example", disposable.CheckMX()) {
		t.Fatal("records returned with an error were dropped")
	}
}

// One lookup lasts at most the MX timeout.
func TestCheckMXTimesOut(t *testing.T) {
	d := newList(t, testList,
		disposable.WithMXTimeout(20*time.Millisecond),
		disposable.WithMXResolver(disposable.MXResolverFunc(func(ctx context.Context, _ string) ([]*net.MX, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})))
	start := time.Now()
	if d.IsDisposable(context.Background(), "u@front.example", disposable.CheckMX()) {
		t.Fatal("a timed-out lookup made the domain disposable")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("the lookup took %s", elapsed)
	}
}
