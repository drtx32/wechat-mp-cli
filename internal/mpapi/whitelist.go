package mpapi

import (
	"errors"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// ErrCodeIPNotInWhitelist is WeChat's business error code for "the caller's
// IP is not in the Official Account IP allowlist". The upstream message carries
// the IP WeChat OBSERVED for the request, which is the only authoritative
// source for "which address must be allowlisted".
const ErrCodeIPNotInWhitelist = 40164

// ConsoleURL is the user-confirmed WeChat Official Account console entry
// point. The IP allowlist lives under 我的业务与服务 → 公众号 → IP 白名单.
const ConsoleURL = "https://developers.weixin.qq.com/console"

// ipv4Candidate matches a dotted-quad run of digits. It is intentionally
// permissive about the octet values so a malformed address (e.g. "999.1.1.1")
// still reaches the validator and is reported as malformed rather than
// silently skipped.
var ipv4Candidate = regexp.MustCompile(`\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b`)

// leadingIPPattern extracts the address that immediately follows the phrases
// WeChat uses when it names the rejected caller ("invalid ip 1.2.3.4 not in
// whitelist", "ip 1.2.3.4 not in whitelist"). Preferring these over a bare scan
// keeps a "rid" suffix that happens to look like an address from being
// mistaken for the observed IP.
var leadingIPPattern = regexp.MustCompile(`(?i)\b(?:invalid\s+ip|ip)\s*[:=]?\s*([0-9]{1,3}(?:\.[0-9]{1,3}){3})`)

// ObservedSourceIP extracts the caller IP WeChat reported in a 40164 error.
//
// It returns ("", false) when the message carries no address at all (the
// "missing IP" case) and ("", false) when the only candidate is malformed
// (e.g. "999.1.1.1"). Callers MUST NOT substitute a generic public-IP lookup
// for this value: the allowlist entry has to match the address WeChat saw,
// which is the proxy egress address when a proxy is configured.
func ObservedSourceIP(err *APIError) (string, bool) {
	if err == nil || err.ErrCode != ErrCodeIPNotInWhitelist {
		return "", false
	}
	return ParseObservedIP(err.ErrMsg)
}

// ParseObservedIP extracts a valid IPv4 address from a WeChat error message.
// It returns ("", false) when no valid address is present.
func ParseObservedIP(message string) (string, bool) {
	message = strings.TrimSpace(message)
	if message == "" {
		return "", false
	}
	if m := leadingIPPattern.FindStringSubmatch(message); len(m) == 2 {
		if ip, ok := normalizeIPv4(m[1]); ok {
			return ip, true
		}
	}
	for _, candidate := range ipv4Candidate.FindAllString(message, -1) {
		if ip, ok := normalizeIPv4(candidate); ok {
			return ip, true
		}
	}
	return "", false
}

// normalizeIPv4 validates a dotted-quad candidate and returns it in canonical
// form. Rejecting a malformed candidate (rather than passing it through) keeps
// the diagnostic honest: the CLI reports "malformed" instead of telling the
// user to allowlist an address WeChat never named.
func normalizeIPv4(candidate string) (string, bool) {
	parts := strings.Split(candidate, ".")
	if len(parts) != 4 {
		return "", false
	}
	out := make([]string, 0, 4)
	for _, part := range parts {
		if part == "" || len(part) > 3 {
			return "", false
		}
		value, err := strconv.Atoi(part)
		if err != nil || value < 0 || value > 255 {
			return "", false
		}
		out = append(out, strconv.Itoa(value))
	}
	canonical := strings.Join(out, ".")
	if net.ParseIP(canonical) == nil {
		return "", false
	}
	return canonical, true
}

// IsIPWhitelistError reports whether err is WeChat's 40164 "caller IP is not
// in the allowlist" business error.
func IsIPWhitelistError(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return apiErr.ErrCode == ErrCodeIPNotInWhitelist
}
