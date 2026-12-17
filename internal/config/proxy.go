package config

import (
	"net/url"
	"strings"
)

// A proxy URL may carry a password. SEC-SPEC §4 says the config file holds
// zero secrets — only non-sensitive metadata and a storage marker — so the
// password is split off the URL and stored encrypted, while the rest of the
// URL (scheme, host, port, username) stays readable.
//
// The split is lossless: the two halves rebuild a URL that addresses the same
// proxy.

// splitProxyPassword splits a proxy URL into the part that may stay in clear
// text and the password it carries. hasPassword reports whether the URL had
// a password at all.
func splitProxyPassword(raw string) (clearURL, password string, hasPassword bool) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User == nil {
		// A URL the parser rejects cannot be split safely, so it is kept as
		// it is — exactly as before.
		return value, "", false
	}
	pass, ok := parsed.User.Password()
	if !ok {
		return value, "", false
	}
	parsed.User = url.User(parsed.User.Username())
	return parsed.String(), pass, true
}

// joinProxyPassword rebuilds a proxy URL from its clear-text part and the
// password that was split off it.
func joinProxyPassword(clearURL, password string) string {
	if clearURL == "" || password == "" {
		return clearURL
	}
	parsed, err := url.Parse(clearURL)
	if err != nil || parsed.User == nil {
		return clearURL
	}
	parsed.User = url.UserPassword(parsed.User.Username(), password)
	return parsed.String()
}
