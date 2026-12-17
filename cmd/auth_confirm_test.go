package cmd

import (
	"testing"
	"time"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
)

// useTempHome points the configuration directory at a scratch HOME so a test
// never touches the developer's real credentials or token cache.
func useTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// TestConfirmCachesTheTokenWithItsOriginalDeadline is the regression for the
// P2 review finding: confirming the sign-in later must not extend the
// lifetime WeChat granted. The cached expiry is the absolute deadline of the
// verification, not "now + expires_in".
func TestConfirmCachesTheTokenWithItsOriginalDeadline(t *testing.T) {
	useTempHome(t)

	deadline := time.Now().Add(45 * time.Minute).Truncate(time.Second)
	pending := &config.PendingLogin{
		AppID:          "wx1",
		AccessToken:    "synthetic-access-token",
		ExpiresIn:      7200,
		TokenExpiresAt: deadline,
	}
	persistVerifiedToken(pending)

	cached, ok := config.LoadCachedToken("wx1")
	if !ok {
		t.Fatal("the verified token was not cached")
	}
	if !cached.ExpiresAt.Equal(deadline) {
		t.Fatalf("the cached expiry = %v, want the original deadline %v", cached.ExpiresAt, deadline)
	}
	// The old behaviour cached "now + expires_in", which is two hours from
	// here. The token must not outlive what WeChat granted.
	if cached.ExpiresAt.After(time.Now().Add(2 * time.Hour)) {
		t.Fatalf("the cached expiry %v is beyond the lifetime WeChat granted", cached.ExpiresAt)
	}
}

// TestConfirmDoesNotCacheAnExpiredToken asserts a token that expired before
// the confirmation is not cached: handing out a dead token would make the
// next command fail with a confusing authentication error.
func TestConfirmDoesNotCacheAnExpiredToken(t *testing.T) {
	useTempHome(t)

	pending := &config.PendingLogin{
		AppID:          "wx2",
		AccessToken:    "synthetic-access-token",
		ExpiresIn:      7200,
		TokenExpiresAt: time.Now().Add(-time.Minute),
	}
	persistVerifiedToken(pending)
	if _, ok := config.LoadCachedToken("wx2"); ok {
		t.Fatal("an expired token must not be cached")
	}
}

// TestConfirmIgnoresATokenWithoutADeadline asserts a staged token without an
// absolute deadline is not cached: without one the lifetime cannot be known,
// and guessing it is exactly the bug the review found.
func TestConfirmIgnoresATokenWithoutADeadline(t *testing.T) {
	useTempHome(t)

	pending := &config.PendingLogin{
		AppID:       "wx3",
		AccessToken: "synthetic-access-token",
		ExpiresIn:   7200,
	}
	persistVerifiedToken(pending)
	if _, ok := config.LoadCachedToken("wx3"); ok {
		t.Fatal("a token without a deadline must not be cached")
	}
}
