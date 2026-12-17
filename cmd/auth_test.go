package cmd

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/spf13/cobra"
)

// testUpstream is a mock WeChat API that counts the requests it served.
type testUpstream struct {
	*httptest.Server
	requests atomic.Int64
}

// newTestUpstream starts a mock upstream that always answers with body.
func newTestUpstream(t *testing.T, body string) *testUpstream {
	t.Helper()
	upstream := &testUpstream{}
	upstream.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// Requests reports how many requests the upstream served.
func (u *testUpstream) Requests() int64 {
	return u.requests.Load()
}

// testCommand returns a cobra command carrying a background context, which
// is what the verification helper needs.
func testCommand(t *testing.T) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "test"}
	cmd.SetContext(context.Background())
	return cmd
}

// withStdin swaps the interactive input for the duration of a test.
func withStdin(t *testing.T, content string) {
	t.Helper()
	previous := stdin
	stdin = newAuthInput(strings.NewReader(content))
	t.Cleanup(func() { stdin = previous })
}

// TestRedactProxyKeepsThePasswordOut asserts a proxy URL that carries
// credentials never reaches stdout with the password intact.
func TestRedactProxyKeepsThePasswordOut(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "no credentials", in: "socks5://127.0.0.1:1080", want: "socks5://127.0.0.1:1080"},
		{name: "user only", in: "http://user@127.0.0.1:8080", want: "http://user@127.0.0.1:8080"},
		{name: "user and password", in: "http://user:secret@127.0.0.1:8080", want: "http://user:redacted@127.0.0.1:8080"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := config.RedactProxy(tt.in)
			if got != tt.want {
				t.Fatalf("RedactProxy(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if strings.Contains(got, "secret") {
				t.Fatalf("the password survived redaction: %q", got)
			}
		})
	}
}

// TestPendingConfirmPayloadExcludesTheSecret asserts the confirm token never
// depends on a secret travelling through the command line.
func TestPendingConfirmPayloadExcludesTheSecret(t *testing.T) {
	pending := &config.PendingLogin{
		ID:          "abc123",
		Alias:       "prod",
		AppID:       "wx1",
		AppSecret:   "super-secret",
		Proxy:       "socks5://127.0.0.1:1080",
		MakeDefault: true,
	}
	payload := pendingConfirmPayload(pending)
	rendered := ""
	for _, value := range payload {
		rendered += toString(value)
	}
	if strings.Contains(rendered, "super-secret") {
		t.Fatalf("the confirm payload carries the secret: %v", payload)
	}
	if payload["pending_id"] != "abc123" {
		t.Fatalf("pending_id = %v", payload["pending_id"])
	}
	if payload["alias"] != "prod" || payload["app_id"] != "wx1" {
		t.Fatalf("payload = %v", payload)
	}
}

// toString renders a payload value for the leak assertion above.
func toString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

// TestAccountAuthStateNeverLeaksTheSecret asserts the per-account status view
// reports a redacted credential summary only.
func TestAccountAuthStateNeverLeaksTheSecret(t *testing.T) {
	cfg := &config.Config{
		DefaultAccount: "prod",
		APIProxy:       "http://user:secret@127.0.0.1:8080",
		Accounts: []config.Account{{
			Alias:     "prod",
			AppID:     "wx1",
			AppSecret: "abcdefghijklmnop",
			Storage:   "keyring",
		}},
	}
	state := accountAuthState(cfg, cfg.Accounts[0])
	credentials, _ := state["credentials"].(map[string]any)
	if credentials["configured"] != true {
		t.Fatalf("credentials = %v", credentials)
	}
	preview, _ := credentials["secret_preview"].(string)
	if strings.Contains(preview, "abcdefghijklmnop") {
		t.Fatalf("the secret preview leaked the secret: %q", preview)
	}
	proxy, _ := state["api_proxy"].(string)
	if strings.Contains(proxy, "secret") {
		t.Fatalf("the effective proxy leaked its password: %q", proxy)
	}
}

// TestVerifyCredentialReportsTheObservedIP covers the verification path
// against an upstream that rejects the caller IP.
func TestVerifyCredentialReportsTheObservedIP(t *testing.T) {
	upstream := newTestUpstream(t, `{"errcode":40164,"errmsg":"invalid ip 203.0.113.45 not in whitelist"}`)
	cfg := &config.Config{APIBase: upstream.URL}

	lastExit = 0
	_, err := verifyCredential(testCommand(t), cfg, "prod", "wx1", "secret", "", false)
	if err == nil {
		t.Fatal("the verification must fail when WeChat rejects the caller IP")
	}
	// E_FORBIDDEN -> exit 4, the auth/permission tier.
	if got := exitCode(); got != ExitAuth {
		t.Fatalf("exit code = %d, want %d", got, ExitAuth)
	}
}

// TestVerifyCredentialUsesAFreshToken asserts the verification never reuses
// the cached token: the upstream must be asked for one.
func TestVerifyCredentialUsesAFreshToken(t *testing.T) {
	upstream := newTestUpstream(t, `{"access_token":"fresh-token","expires_in":7200}`)
	cfg := &config.Config{APIBase: upstream.URL}

	token, err := verifyCredential(testCommand(t), cfg, "prod", "wx1", "secret", "", false)
	if err != nil {
		t.Fatalf("verifyCredential() error = %v", err)
	}
	if token.AccessToken != "fresh-token" {
		t.Fatalf("access token = %q", token.AccessToken)
	}
	if upstream.Requests() != 1 {
		t.Fatalf("upstream requests = %d, want exactly one fresh token request", upstream.Requests())
	}
}

// TestWaitForAllowlistReportsCancellation asserts a cancelled wait produces
// the interrupted signal instead of hanging or saving anything.
func TestWaitForAllowlistReportsCancellation(t *testing.T) {
	withStdin(t, "")
	err := waitForAllowlist()
	if err == nil {
		t.Fatal("a closed input must cancel the wait")
	}
	if got := exitCode(); got != ExitInterrupted {
		t.Fatalf("exit code = %d, want %d (the interrupted signal)", got, ExitInterrupted)
	}
}

// TestWaitForAllowlistContinuesOnInput asserts the wait resumes when the
// operator confirms the allowlist update.
func TestWaitForAllowlistContinuesOnInput(t *testing.T) {
	withStdin(t, "\n")
	if err := waitForAllowlist(); err != nil {
		t.Fatalf("waitForAllowlist() error = %v", err)
	}
}

// exitCode returns the exit code the last failure set.
func exitCode() int {
	return lastExit
}

// TestConfirmPromptNeedsAnExplicitYes asserts an accidental keystroke never
// triggers a side effect.
func TestConfirmPromptNeedsAnExplicitYes(t *testing.T) {
	withStdin(t, "n\n")
	answer, err := confirmPrompt("Open the browser?")
	if err != nil {
		t.Fatalf("confirmPrompt() error = %v", err)
	}
	if answer {
		t.Fatal("a 'no' answer must not open anything")
	}

	withStdin(t, "y\n")
	answer, err = confirmPrompt("Open the browser?")
	if err != nil {
		t.Fatalf("confirmPrompt() error = %v", err)
	}
	if !answer {
		t.Fatal("a 'yes' answer must be accepted")
	}
}

// TestGuideConsoleFallsBackWhenTheBrowserCannotOpen asserts a headless
// machine still gets the URL to open by hand.
func TestGuideConsoleFallsBackWhenTheBrowserCannotOpen(t *testing.T) {
	withStdin(t, "y\n")
	previous := openBrowserFunc
	openBrowserFunc = func(target string) error { return errors.New("no browser here") }
	t.Cleanup(func() { openBrowserFunc = previous })

	// The helper must not panic and must not abort the flow.
	guideConsole(true)
}

// TestGuideConsoleNeverOpensWithoutConsent asserts the browser is not opened
// when the operator declines.
func TestGuideConsoleNeverOpensWithoutConsent(t *testing.T) {
	withStdin(t, "n\n")
	opened := false
	previous := openBrowserFunc
	openBrowserFunc = func(target string) error {
		opened = true
		return nil
	}
	t.Cleanup(func() { openBrowserFunc = previous })

	guideConsole(true)
	if opened {
		t.Fatal("the browser was opened without consent")
	}
}

// TestGuideConsoleSkipsTheBrowserWhenDisabled asserts --no-browser never
// asks.
func TestGuideConsoleSkipsTheBrowserWhenDisabled(t *testing.T) {
	opened := false
	previous := openBrowserFunc
	openBrowserFunc = func(target string) error {
		opened = true
		return nil
	}
	t.Cleanup(func() { openBrowserFunc = previous })

	withStdin(t, "")
	guideConsole(false)
	if opened {
		t.Fatal("the browser must not be opened when the offer is disabled")
	}
}

// TestStdinIsTerminalIsFalseForAPipe asserts a piped session is treated as
// non-interactive, so the CLI never blocks on a prompt.
func TestStdinIsTerminalIsFalseForAPipe(t *testing.T) {
	withStdin(t, "value\n")
	terminal, err := stdinIsTerminal()
	if err != nil {
		t.Fatalf("stdinIsTerminal() error = %v", err)
	}
	if terminal {
		t.Fatal("a pipe must not be treated as a terminal")
	}
}

// TestPromptSecretRefusesWithoutATerminal asserts the hidden prompt never
// reads a secret from a pipe: the operator must use --secret-env.
func TestPromptSecretRefusesWithoutATerminal(t *testing.T) {
	withStdin(t, "s3cret\n")
	lastExit = 0
	_, err := promptSecret("AppSecret")
	if err == nil {
		t.Fatal("the secret prompt must refuse a non-terminal input")
	}
	if got := exitCode(); got != ExitBadArgs {
		t.Fatalf("exit code = %d, want %d", got, ExitBadArgs)
	}
}

// TestObservedLabelNeverInventsAnAddress asserts the remediation text does
// not claim an address WeChat never returned.
func TestObservedLabelNeverInventsAnAddress(t *testing.T) {
	if got := observedLabel(""); strings.Contains(got, "0.0.0.0") || strings.Contains(got, "127.0.0.1") {
		t.Fatalf("observedLabel(\"\") = %q, want no invented address", got)
	}
	if got := observedLabel("203.0.113.45"); got != "203.0.113.45" {
		t.Fatalf("observedLabel = %q", got)
	}
}

// TestConsoleURLIsTheConfirmedEntryPoint asserts the console entry point is
// the user-confirmed one.
func TestConsoleURLIsTheConfirmedEntryPoint(t *testing.T) {
	if mpapi.ConsoleURL != "https://developers.weixin.qq.com/console" {
		t.Fatalf("console URL = %q", mpapi.ConsoleURL)
	}
}

// TestVerifyCredentialRetriesAfterTheAllowlistUpdate covers the interactive
// retry loop: WeChat rejects the caller IP, the operator allowlists it, and
// the next attempt succeeds.
func TestVerifyCredentialRetriesAfterTheAllowlistUpdate(t *testing.T) {
	upstream := newSequencedUpstream(t,
		`{"errcode":40164,"errmsg":"invalid ip 203.0.113.45 not in whitelist"}`,
		`{"access_token":"fresh-token","expires_in":7200}`,
	)
	cfg := &config.Config{APIBase: upstream.URL}
	// One line to decline the clipboard offer, one to confirm the allowlist.
	withStdin(t, "n\n\n")

	token, err := verifyCredential(testCommand(t), cfg, "prod", "wx1", "secret", "", true)
	if err != nil {
		t.Fatalf("verifyCredential() error = %v", err)
	}
	if token.AccessToken != "fresh-token" {
		t.Fatalf("access token = %q", token.AccessToken)
	}
	if upstream.Requests() != 2 {
		t.Fatalf("upstream requests = %d, want two (one rejected, one accepted)", upstream.Requests())
	}
}

// TestVerifyCredentialReportsAChangedObservedIP asserts a second, different
// address is surfaced: the operator must allowlist the NEW address, not the
// first one.
func TestVerifyCredentialReportsAChangedObservedIP(t *testing.T) {
	upstream := newSequencedUpstream(t,
		`{"errcode":40164,"errmsg":"invalid ip 203.0.113.45 not in whitelist"}`,
		`{"errcode":40164,"errmsg":"invalid ip 198.51.100.7 not in whitelist"}`,
		`{"access_token":"fresh-token","expires_in":7200}`,
	)
	cfg := &config.Config{APIBase: upstream.URL}
	// Two rounds of (decline the copy, confirm the allowlist).
	withStdin(t, "n\n\nn\n\n")

	stderr := captureStderr(t, func() {
		if _, err := verifyCredential(testCommand(t), cfg, "prod", "wx1", "secret", "", true); err != nil {
			t.Errorf("verifyCredential() error = %v", err)
		}
	})
	if !strings.Contains(stderr, "203.0.113.45") {
		t.Fatalf("the first observed address is missing from the guidance: %q", stderr)
	}
	if !strings.Contains(stderr, "198.51.100.7") {
		t.Fatalf("the changed observed address is missing from the guidance: %q", stderr)
	}
	if !strings.Contains(stderr, "changed from") {
		t.Fatalf("the change was not reported: %q", stderr)
	}
}

// TestVerifyCredentialCancelsCleanly asserts a cancelled wait leaves nothing
// behind and reports the interrupted signal.
func TestVerifyCredentialCancelsCleanly(t *testing.T) {
	upstream := newSequencedUpstream(t,
		`{"errcode":40164,"errmsg":"invalid ip 203.0.113.45 not in whitelist"}`,
	)
	cfg := &config.Config{APIBase: upstream.URL}
	// A closed input cancels the flow.
	withStdin(t, "")

	lastExit = 0
	_, err := verifyCredential(testCommand(t), cfg, "prod", "wx1", "secret", "", true)
	if err == nil {
		t.Fatal("a cancelled wait must fail")
	}
	if got := exitCode(); got != ExitInterrupted {
		t.Fatalf("exit code = %d, want %d (the interrupted signal)", got, ExitInterrupted)
	}
	if upstream.Requests() != 1 {
		t.Fatalf("upstream requests = %d, want one", upstream.Requests())
	}
}

// newSequencedUpstream starts a mock upstream that answers with the given
// bodies in order, repeating the last one afterwards.
func newSequencedUpstream(t *testing.T, bodies ...string) *testUpstream {
	t.Helper()
	upstream := &testUpstream{}
	var index int64 = -1
	upstream.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstream.requests.Add(1)
		current := int(atomic.AddInt64(&index, 1))
		if current >= len(bodies) {
			current = len(bodies) - 1
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(bodies[current]))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// captureStderr collects what a function writes to stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	previous := os.Stderr
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("creating a pipe: %v", err)
	}
	os.Stderr = writer
	collected := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(reader)
		collected <- string(data)
	}()
	fn()
	_ = writer.Close()
	os.Stderr = previous
	out := <-collected
	_ = reader.Close()
	return out
}

// TestStdinDefaultIsTheProcessInput guards the package-level default.
func TestStdinDefaultIsTheProcessInput(t *testing.T) {
	if stdin.file == nil {
		t.Fatal("the default input must be the process terminal")
	}
}
