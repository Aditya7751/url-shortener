package utils

import (
	"fmt"
	"net/url"
	"strings"
)

// MaxURLLength caps how long an original URL may be. This guards against
// absurdly large inputs while comfortably allowing real-world URLs.
const MaxURLLength = 2048

// ValidateURL checks that raw is a well-formed absolute HTTP(S) URL suitable
// for shortening. It returns a descriptive error explaining what is wrong so
// callers can surface it to the client.
func ValidateURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("url is empty")
	}
	if len(raw) > MaxURLLength {
		return fmt.Errorf("url exceeds maximum length of %d characters", MaxURLLength)
	}

	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("url is malformed: %w", err)
	}

	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("url must use http or https scheme")
	}

	// A valid absolute URL must have a host (e.g. "https://" alone is invalid,
	// and "http:///path" has an empty host).
	if u.Host == "" {
		return fmt.Errorf("url must include a host")
	}

	// Reject hosts without a dot and that aren't localhost, which usually
	// signals a typo or a non-routable single-label name.
	host := u.Hostname()
	if host != "localhost" && !strings.Contains(host, ".") {
		return fmt.Errorf("url host %q is not valid", host)
	}

	return nil
}

// Alias length bounds.
const (
	MinAliasLength = 1
	MaxAliasLength = 32
)

// reservedAliases are codes that collide with real routes or are otherwise
// not allowed as custom aliases. Compared case-insensitively.
var reservedAliases = map[string]bool{
	"shorten": true,
	"urls":    true,
	"health":  true,
}

// ValidateAlias checks a user-supplied custom alias: it must be base62,
// within the length bounds, and not a reserved word. It returns a
// descriptive error explaining any violation.
func ValidateAlias(alias string) error {
	if len(alias) < MinAliasLength || len(alias) > MaxAliasLength {
		return fmt.Errorf("alias must be between %d and %d characters", MinAliasLength, MaxAliasLength)
	}
	for _, r := range alias {
		if !strings.ContainsRune(Alphabet, r) {
			return fmt.Errorf("alias may only contain base62 characters (0-9, A-Z, a-z)")
		}
	}
	if reservedAliases[strings.ToLower(alias)] {
		return fmt.Errorf("alias %q is reserved", alias)
	}
	return nil
}
