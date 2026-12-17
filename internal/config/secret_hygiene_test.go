package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestPublicAccountsNeverCarriesTheProxyPassword is the regression for the
// P1 review finding: the public account roster is printed to stdout, so a
// proxy URL that carries a password must not survive into it.
func TestPublicAccountsNeverCarriesTheProxyPassword(t *testing.T) {
	cfg := &Config{
		DefaultAccount: "prod",
		APIProxy:       "http://global:synthetic-global-password@127.0.0.1:8080",
		Accounts: []Account{
			{
				Alias:     "prod",
				AppID:     "wx1",
				AppSecret: "synthetic-secret",
				Source:    "config",
				Proxy:     "http://own:synthetic-own-password@127.0.0.1:9090",
			},
			{
				Alias:  "stage",
				AppID:  "wx2",
				Source: "config",
			},
		},
	}
	accounts := PublicAccounts(cfg)
	if len(accounts) != 2 {
		t.Fatalf("len(accounts) = %d, want 2", len(accounts))
	}
	// The whole roster is serialized the way the CLI prints it, so the
	// assertion covers every field, not only the ones under test.
	encoded, err := json.Marshal(accounts)
	if err != nil {
		t.Fatalf("marshaling the roster: %v", err)
	}
	rendered := string(encoded)
	for _, password := range []string{"synthetic-global-password", "synthetic-own-password"} {
		if strings.Contains(rendered, password) {
			t.Fatalf("the public roster leaked the proxy password %q: %s", password, rendered)
		}
	}
	if accounts[0].Proxy != "http://own:redacted@127.0.0.1:9090" {
		t.Fatalf("Proxy = %q, want the redacted URL", accounts[0].Proxy)
	}
	if accounts[0].EffectiveProxy != "http://own:redacted@127.0.0.1:9090" {
		t.Fatalf("EffectiveProxy = %q, want the redacted URL", accounts[0].EffectiveProxy)
	}
	// The account without an override falls back to the global proxy, which
	// is redacted as well.
	if accounts[1].EffectiveProxy != "http://global:redacted@127.0.0.1:8080" {
		t.Fatalf("EffectiveProxy = %q, want the redacted global proxy", accounts[1].EffectiveProxy)
	}
}

// TestRedactProxyHandlesAnUnparseableURL asserts the redaction still holds
// for a URL the parser rejects: the password must not survive in the text.
func TestRedactProxyHandlesAnUnparseableURL(t *testing.T) {
	got := RedactProxy("http://user:synthetic-password@127.0.0.1:8080/\x7f")
	if strings.Contains(got, "synthetic-password") {
		t.Fatalf("the password survived redaction: %q", got)
	}
	if !strings.Contains(got, "user:redacted@") {
		t.Fatalf("RedactProxy = %q, want the userinfo redacted", got)
	}
}

// TestPendingLoginKeepsTheAccessTokenEncrypted is the regression for the P1
// review finding: the staged verification token is a usable bearer
// credential, so it must not be readable in the pending-login file.
func TestPendingLoginKeepsTheAccessTokenEncrypted(t *testing.T) {
	home := useTempHome(t)
	pending := &PendingLogin{
		Alias:       "prod",
		AppID:       "wx1",
		AppSecret:   "synthetic-secret",
		AccessToken: "synthetic-access-token",
		ExpiresIn:   7200,
	}
	if err := SavePendingLogin(pending); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(home, ".wechat-mp-cli", "pending-login.json"))
	if err != nil {
		t.Fatalf("reading the pending record: %v", err)
	}
	body := string(raw)
	if strings.Contains(body, "synthetic-access-token") {
		t.Fatal("the pending record stores the access token in clear text")
	}
	// No plaintext token field may exist at all, not only no plaintext value.
	if strings.Contains(body, `"access_token":`) {
		t.Fatalf("the pending record still has a plaintext access_token field: %s", body)
	}
	if !strings.Contains(body, "access_token_enc") {
		t.Fatalf("the pending record does not carry the encrypted token: %s", body)
	}
	// The token still round-trips: encryption must not lose it.
	loaded, err := LoadPendingLogin()
	if err != nil {
		t.Fatalf("LoadPendingLogin() error = %v", err)
	}
	if loaded.AccessToken != "synthetic-access-token" {
		t.Fatalf("AccessToken = %q, want the staged token", loaded.AccessToken)
	}
}

// TestPendingLoginKeepsTheAbsoluteTokenExpiry is the regression for the P2
// review finding: the token's deadline is fixed when it is minted, so the
// staged record carries the absolute instant and never a remaining lifetime
// that a later confirmation could extend.
func TestPendingLoginKeepsTheAbsoluteTokenExpiry(t *testing.T) {
	useTempHome(t)
	absolute := time.Now().Add(90 * time.Minute).Truncate(time.Second)
	pending := &PendingLogin{
		Alias:          "prod",
		AppID:          "wx1",
		AppSecret:      "synthetic-secret",
		AccessToken:    "synthetic-access-token",
		ExpiresIn:      7200,
		TokenExpiresAt: absolute,
	}
	if err := SavePendingLogin(pending); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	loaded, err := LoadPendingLogin()
	if err != nil {
		t.Fatalf("LoadPendingLogin() error = %v", err)
	}
	if !loaded.TokenExpiresAt.Equal(absolute) {
		t.Fatalf("TokenExpiresAt = %v, want the original %v", loaded.TokenExpiresAt, absolute)
	}
	// The lifetime must not have been recomputed from the save time.
	if remaining := time.Until(loaded.TokenExpiresAt); remaining > 91*time.Minute {
		t.Fatalf("the staged token still has %v left, want the original deadline", remaining)
	}
}

// TestSavePendingLoginDerivesTheExpiryFromTheLifetime covers a caller that
// knows the lifetime but not the deadline: the deadline is computed once, at
// the save, and never moves afterwards.
func TestSavePendingLoginDerivesTheExpiryFromTheLifetime(t *testing.T) {
	useTempHome(t)
	pending := &PendingLogin{
		Alias:       "prod",
		AppID:       "wx1",
		AppSecret:   "synthetic-secret",
		AccessToken: "synthetic-access-token",
		ExpiresIn:   600,
	}
	if err := SavePendingLogin(pending); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	if pending.TokenExpiresAt.IsZero() {
		t.Fatal("SavePendingLogin() did not fix the token deadline")
	}
	loaded, err := LoadPendingLogin()
	if err != nil {
		t.Fatalf("LoadPendingLogin() error = %v", err)
	}
	if !loaded.TokenExpiresAt.Equal(pending.TokenExpiresAt) {
		t.Fatalf("TokenExpiresAt = %v, want %v", loaded.TokenExpiresAt, pending.TokenExpiresAt)
	}
}
