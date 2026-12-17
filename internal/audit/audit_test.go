package audit

import (
	"strings"
	"testing"
)

// TestSanitizeArgsRedactsProxyPasswords: a proxy URL may carry a password, so
// the audit trail keeps the URL but not the password.
func TestSanitizeArgsRedactsProxyPasswords(t *testing.T) {
	cases := [][]string{
		{"setup", "account", "add", "--proxy", "http://alice:synthetic-password@127.0.0.1:9090"},
		{"setup", "account", "add", "--proxy=http://alice:synthetic-password@127.0.0.1:9090"},
		{"setup", "proxy", "set", "--url", "http://alice:synthetic-password@127.0.0.1:9090"},
	}
	for _, args := range cases {
		got := sanitizeArgs(args)
		joined := strings.Join(got, " ")
		if strings.Contains(joined, "synthetic-password") {
			t.Fatalf("the audit trail leaked the proxy password: %v", got)
		}
		if !strings.Contains(joined, "redacted") {
			t.Fatalf("the audit trail should keep the redacted URL: %v", got)
		}
		if !strings.Contains(joined, "127.0.0.1:9090") {
			t.Fatalf("the audit trail should keep the proxy host: %v", got)
		}
	}
}

// TestSanitizeArgsStillDropsSecretFlagValues guards the existing behaviour:
// the value of a sensitive flag is dropped, not merely redacted.
func TestSanitizeArgsStillDropsSecretFlagValues(t *testing.T) {
	got := sanitizeArgs([]string{"setup", "account", "add", "--secret", "synthetic-secret", "--alias", "prod"})
	joined := strings.Join(got, " ")
	if strings.Contains(joined, "synthetic-secret") {
		t.Fatalf("the audit trail leaked the secret: %v", got)
	}
	if !strings.Contains(joined, "prod") {
		t.Fatalf("the audit trail should keep the non-sensitive arguments: %v", got)
	}
}
