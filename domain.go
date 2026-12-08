package disposable

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

// profile maps and validates domain names the way Laravel for Go's email rule does, so a domain
// that rule accepts always normalises here.
var profile = idna.New(idna.MapForLookup(), idna.StrictDomainName(true), idna.ValidateLabels(true), idna.VerifyDNSLength(true), idna.BidiRule())

// MaxEmailBytes bounds the raw text the checks read before any mapping: a longer email string
// is not an address, and the checks answer false without looking at it. The Laravel rule
// rejects a longer value as an invalid address before running the email rule.
const MaxEmailBytes = 4096

// MaxEntryBytes bounds the keys that take part in matching: a domain name is at most 253
// bytes. IDNA enforces it on a name it accepts; it is enforced here on a fallback key. An
// entry whose key would be longer can never be matched; it stays in the list as stored.
const MaxEntryBytes = 253

// fallbackPrefix starts the key of a name IDNA rejects, so that key can never equal the ASCII
// form of a valid name: an A-label starts with a letter or a digit.
const fallbackPrefix = "~"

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

// fallbackKey is the key of a name IDNA rejects: its lower-case text without a trailing ASCII
// root dot, which is what PHP compared every domain as, behind the fallback prefix. The whole
// key is at most MaxEntryBytes, or it is no key: Unicode lower-casing can make the text
// longer, an invalid byte becoming a three-byte replacement character.
func fallbackKey(name string) (string, bool) {
	key := fallbackPrefix + strings.ToLower(strings.TrimSuffix(name, "."))
	if len(key) <= len(fallbackPrefix) || len(key) > MaxEntryBytes {
		return "", false
	}
	return key, true
}

// candidateKeys returns the key a domain is matched by: its ASCII form when IDNA accepts it,
// and nothing else, so two different domain names never share a key. A name IDNA rejects keeps
// the fallback key, in a namespace of its own. A name with two root dots, or too long to read,
// has none.
func candidateKeys(domain string) []string {
	name, ok := trimRootDot(domain)
	if !ok || len(name) > MaxEmailBytes {
		return nil
	}
	if ascii, ok := normalizeDomain(name); ok {
		return []string{ascii}
	}
	if key, ok := fallbackKey(name); ok {
		return []string{key}
	}
	return nil
}

// parentKeys returns the keys of the domains above domain, for subdomain matching, each taken
// from the spelling as written: a part that IDNA accepts has its ASCII form, any other its
// fallback key. A valid name gives the parts of its ASCII form. A rejected name gives one key
// per part of its own text, so a parent that is a valid name keeps its identity: the parent of
// "bad_.İ.example" is "İ.example", not "i.example", although Go lower-cases both to one text.
// A name without a key of its own has no parents either.
func parentKeys(domain string) []string {
	name, ok := trimRootDot(domain)
	if !ok || len(name) > MaxEmailBytes {
		return nil
	}
	keys := candidateKeys(name)
	if len(keys) == 0 {
		return nil
	}
	text, valid := keys[0], !strings.HasPrefix(keys[0], fallbackPrefix)
	if !valid {
		text = name
	}
	var parents []string
	for i := range len(text) - 1 {
		if text[i] != '.' {
			continue
		}
		part := text[i+1:]
		if valid {
			parents = append(parents, part)
		} else {
			parents = append(parents, candidateKeys(part)...)
		}
	}
	return parents
}

// entryKeys returns the key a list entry or a whitelist entry is matched by, the same way.
func entryKeys(entry string) []string {
	return candidateKeys(entry)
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
