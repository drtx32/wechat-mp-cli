package mpapi

import "testing"

// TestParseObservedIP pins the 40164 IP extraction contract. The address
// WeChat observed is the only one an operator can allowlist, so the parser
// must return exactly what WeChat named — and must never invent an address
// when WeChat did not name one.
func TestParseObservedIP(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    string
		wantOK  bool
	}{
		{
			name:    "classic invalid ip message",
			message: "invalid ip 203.0.113.45 not in whitelist rid: 8f3c1a2b-3c4d",
			want:    "203.0.113.45",
			wantOK:  true,
		},
		{
			name:    "ip without the invalid prefix",
			message: "ip 198.51.100.7 not in whitelist",
			want:    "198.51.100.7",
			wantOK:  true,
		},
		{
			name:    "leading zero octets are normalized",
			message: "invalid ip 010.001.001.001 not in whitelist",
			want:    "10.1.1.1",
			wantOK:  true,
		},
		{
			name:    "missing address",
			message: "invalid ip not in whitelist rid: abc123",
			wantOK:  false,
		},
		{
			name:    "malformed address with an out of range octet",
			message: "invalid ip 999.1.1.1 not in whitelist",
			wantOK:  false,
		},
		{
			name:    "malformed address with too few octets",
			message: "invalid ip 1.2.3 not in whitelist",
			wantOK:  false,
		},
		{
			name:    "empty message",
			message: "",
			wantOK:  false,
		},
		{
			name:    "a rid that looks like an address is not preferred",
			message: "invalid ip 1.2.3.4 not in whitelist rid: 5.6.7.8",
			want:    "1.2.3.4",
			wantOK:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseObservedIP(tt.message)
			if ok != tt.wantOK {
				t.Fatalf("ParseObservedIP(%q) ok = %v, want %v (ip=%q)", tt.message, ok, tt.wantOK, got)
			}
			if got != tt.want {
				t.Fatalf("ParseObservedIP(%q) = %q, want %q", tt.message, got, tt.want)
			}
		})
	}
}

// TestObservedSourceIPOnlyForWhitelistErrors asserts the address is only ever
// read out of a 40164 response: another business error must not be mined for
// an address.
func TestObservedSourceIPOnlyForWhitelistErrors(t *testing.T) {
	other := &APIError{ErrCode: 40001, ErrMsg: "invalid credential 1.2.3.4"}
	if ip, ok := ObservedSourceIP(other); ok {
		t.Fatalf("ObservedSourceIP on a non-40164 error = %q, want none", ip)
	}
	allowed := &APIError{ErrCode: 40164, ErrMsg: "invalid ip 1.2.3.4 not in whitelist"}
	ip, ok := ObservedSourceIP(allowed)
	if !ok || ip != "1.2.3.4" {
		t.Fatalf("ObservedSourceIP = (%q, %v), want (1.2.3.4, true)", ip, ok)
	}
	if _, ok := ObservedSourceIP(nil); ok {
		t.Fatal("ObservedSourceIP(nil) must not report an address")
	}
}

// TestIsIPWhitelistError asserts the 40164 detection used by the retry loop.
func TestIsIPWhitelistError(t *testing.T) {
	if !IsIPWhitelistError(&APIError{ErrCode: 40164, ErrMsg: "invalid ip 1.2.3.4 not in whitelist"}) {
		t.Fatal("40164 must be detected as a whitelist error")
	}
	if IsIPWhitelistError(&APIError{ErrCode: 40001}) {
		t.Fatal("40001 must not be detected as a whitelist error")
	}
	if IsIPWhitelistError(nil) {
		t.Fatal("nil must not be detected as a whitelist error")
	}
}
