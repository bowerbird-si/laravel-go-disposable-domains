package disposable

import (
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// profile maps and validates domain names the way Laravel for Go's email rule does, so a domain
// that rule accepts always normalises here.
var profile = idna.New(idna.MapForLookup(), idna.StrictDomainName(true), idna.ValidateLabels(true), idna.VerifyDNSLength(true), idna.BidiRule())

// normalizeDomain returns the ASCII form of a domain name: lower-case, internationalised names
// in punycode, and without one trailing root dot. ok is false for text that is not a domain
// name, such as an empty label, a label over 63 bytes or a name over 253 bytes.
func normalizeDomain(name string) (string, bool) {
	name, ok := trimRootDot(name)
	if !ok {
		return "", false
	}
	if name == "" {
		return "", false
	}
	ascii, err := profile.ToASCII(name)
	if err != nil {
		return "", false
	}
	// The profile rejects a trailing root dot, so it was removed above. Anything else the
	// mapping turns into a trailing dot means a second one.
	if ascii == "" || strings.HasSuffix(ascii, ".") {
		return "", false
	}
	return ascii, true
}

// trimRootDot removes one trailing root dot from name: "." or one of the full-width forms that
// IDNA maps to it. ok is false when a second one follows.
func trimRootDot(name string) (string, bool) {
	last, size := utf8.DecodeLastRuneInString(name)
	if !isRootDot(last) {
		return name, true
	}
	before, _ := utf8.DecodeLastRuneInString(name[:len(name)-size])
	return name[:len(name)-size], !isRootDot(before)
}

func isRootDot(r rune) bool {
	return r == '.' || r == '。' || r == '．' || r == '｡'
}

// fallbackKey is what remains of PHP's comparison when IDNA rejects the text: the lower-cased
// text without a trailing ASCII root dot, compared with each entry as it is written.
func fallbackKey(domain string) string {
	return strings.ToLower(strings.TrimSuffix(domain, "."))
}

// matchKey is the form a domain is compared in: its normalised form or, when IDNA rejects the
// text, the fallback key.
func matchKey(domain string) string {
	if ascii, ok := normalizeDomain(domain); ok {
		return ascii
	}
	return fallbackKey(domain)
}

// candidateKeys returns every key a domain from an email or an MX record is matched by: its own
// normalised form, and the normalised form of its lower-cased text, which is what PHP compared.
func candidateKeys(domain string) []string {
	var keys []string
	add := func(text string) {
		if key := matchKey(text); key != "" {
			keys = append(keys, key)
		}
	}
	add(domain)
	if lower := strings.ToLower(domain); lower != domain {
		add(lower)
	}
	return keys
}

// entryKeys returns every key a list entry or a whitelist entry matches by: its normalised form,
// the normalised form of its lower-case text, and its fallback key. The last two are what PHP's
// Str::lower comparison matched, so an entry matches every domain PHP matched it with.
func entryKeys(entry string) []string {
	var keys []string
	add := func(key string) {
		if key == "" || slices.Contains(keys, key) {
			return
		}
		keys = append(keys, key)
	}
	add(matchKey(entry))
	if lower := strings.ToLower(entry); lower != entry {
		add(matchKey(lower))
	}
	add(fallbackKey(entry))
	return keys
}

// emailDomain returns the domain of an email address: the text after the last "@". PHP took the
// text after the first one, so a quoted local part holding an "@" hid the real domain.
func emailDomain(email string) (string, bool) {
	at := strings.LastIndexByte(email, '@')
	if at < 0 || at == len(email)-1 {
		return "", false
	}
	return email[at+1:], true
}
