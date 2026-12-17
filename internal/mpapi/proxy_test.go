package mpapi

import (
	"strings"
	"testing"
)

// TestNewWithProxyRedactsThePasswordInAnInvalidURL: the URL parser quotes
// the raw URL in its error, so a proxy URL that carries a password would
// reach the error envelope in clear text.
func TestNewWithProxyRedactsThePasswordInAnInvalidURL(t *testing.T) {
	const password = "synthetic-proxy-password"
	_, err := NewWithProxy("https://api.weixin.qq.com", "http://alice:"+password+"@127.0.0.1:90 90")
	if err == nil {
		t.Fatal("NewWithProxy() should reject a malformed proxy URL")
	}
	if strings.Contains(err.Error(), password) {
		t.Fatalf("the error leaked the proxy password: %v", err)
	}
	if !strings.Contains(err.Error(), "redacted") {
		t.Fatalf("the error should carry the redacted URL: %v", err)
	}
}
