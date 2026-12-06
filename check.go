package disposable

import (
	"context"
	"slices"
)

// CheckOption configures one check.
type CheckOption func(*checkSettings)

type checkSettings struct {
	mx bool
}

// CheckMX also matches the domain's MX hosts against the list, PHP's
// isDisposable($email, checkMx: true). The lookup fails open: a domain whose records cannot be
// read is checked by its own name only.
func CheckMX() CheckOption {
	return func(s *checkSettings) { s.mx = true }
}

// IsDisposable reports whether the domain of email is in the list, PHP's isDisposable.
//
// The domain is the text after the last "@". PHP took the text after the first one, so a quoted
// local part holding an "@" hid the domain. A domain is compared in its ASCII form (see the
// package documentation); PHP only lower-cased it.
//
// A subdomain of a listed domain counts when IncludeSubdomains is on. With CheckMX, the MX
// hosts of the domain count too, each at a label boundary, unless a host is the domain itself.
// A listed domain is reported without an MX lookup. The lookup gets the absolute name (with
// its root dot) and a context that ends after WithMXTimeout; a resolver that ignores its
// context is not stopped.
//
// A string over MaxEmailBytes is not an address: the answer is false without reading it.
func (d *Domains) IsDisposable(ctx context.Context, email string, opts ...CheckOption) bool {
	var check checkSettings
	for _, opt := range opts {
		if opt != nil {
			opt(&check)
		}
	}
	if len(email) > MaxEmailBytes {
		return false
	}
	domain, ok := emailDomain(email)
	if !ok {
		// Nothing that resembles an email or a domain: PHP ignores the validator.
		return false
	}
	keys := candidateKeys(domain)
	if len(keys) == 0 {
		return false
	}
	list := d.list(ctx)
	if list.matches(keys, d.includeSubdomains) {
		return true
	}
	if !check.mx {
		return false
	}
	return d.matchesMX(ctx, list, keys, domain)
}

// matchesMX reports whether an MX host of domain is listed. The email domain is already known
// not to match by itself.
func (d *Domains) matchesMX(ctx context.Context, list *snapshot, keys []string, domain string) bool {
	ascii, ok := normalizeDomain(domain)
	if !ok {
		return false // Only a real domain name is looked up.
	}
	for _, host := range d.mxHostKeys(ctx, ascii+".") {
		// PHP drops a host equal to the email domain from the candidates, so it gets the
		// email domain's own rules and no boundary match.
		if slices.Contains(keys, host) {
			continue
		}
		if list.listed(host) || list.hasParent(host) {
			return true
		}
	}
	return false
}

// IsNotDisposable reports whether the domain of email is not in the list: !IsDisposable, PHP's
// isNotDisposable.
func (d *Domains) IsNotDisposable(ctx context.Context, email string, opts ...CheckOption) bool {
	return !d.IsDisposable(ctx, email, opts...)
}

// IsIndisposable is IsNotDisposable under PHP's second name, isIndisposable.
func (d *Domains) IsIndisposable(ctx context.Context, email string, opts ...CheckOption) bool {
	return !d.IsDisposable(ctx, email, opts...)
}
