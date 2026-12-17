package e2e

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Command-level coverage for the guided sign-in and the account roster.
//
// Every scenario drives the real binary against a mock upstream. No real
// credential is ever used: the AppSecret below is a synthetic value that only
// the mock server sees.

// upstreamResponse describes what a mock upstream answers with.
type upstreamResponse struct {
	status int
	body   string
	// delay stalls the response, to exercise the verification timeout.
	delay time.Duration
}

// newUpstream starts a mock WeChat API that always answers with the given
// response.
func newUpstream(t *testing.T, resp upstreamResponse) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if resp.delay > 0 {
			select {
			case <-time.After(resp.delay):
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		status := resp.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp.body))
	}))
	t.Cleanup(server.Close)
	return server
}

// tokenOK is the successful token response.
const tokenOK = `{"access_token":"test-access-token","expires_in":7200}`

// whitelistBody is a 40164 rejection that names the observed caller IP.
const whitelistBody = `{"errcode":40164,"errmsg":"invalid ip 203.0.113.45 not in whitelist rid: 9f2c"}`

// malformedWhitelistBody is a 40164 rejection whose address is not a valid
// IPv4, so no address may be reported.
const malformedWhitelistBody = `{"errcode":40164,"errmsg":"invalid ip 999.1.1.1 not in whitelist"}`

// secretEnv is the environment variable that carries the synthetic AppSecret
// in the sign-in scenarios.
const secretEnv = "WECHAT_TEST_SECRET"

// secretValue is the synthetic AppSecret: it is not a real credential.
const secretValue = "synthetic-secret"

// TestAuthListReportsTheConfiguredRoster covers the read-only roster.
func TestAuthListReportsTheConfiguredRoster(t *testing.T) {
	home := t.TempDir()
	data := decodeOK(t, runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "list"))
	if data["default_account"] != "" {
		t.Fatalf("default_account = %v, want empty", data["default_account"])
	}
	accounts, _ := data["accounts"].([]any)
	if len(accounts) != 0 {
		t.Fatalf("accounts = %v, want none", accounts)
	}
}

// TestAuthStatusReportsTheDefaultAccount covers the per-account auth state.
func TestAuthStatusReportsTheDefaultAccount(t *testing.T) {
	home := t.TempDir()
	data := decodeOK(t, runCLI(home, nil, "--format", "json", "auth", "status"))
	accounts, _ := data["accounts"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("accounts = %v, want one (the env-provided account)", accounts)
	}
	entry, _ := accounts[0].(map[string]any)
	if entry["alias"] != "env" {
		t.Fatalf("alias = %v, want env", entry["alias"])
	}
	credentials, _ := entry["credentials"].(map[string]any)
	if credentials["configured"] != true {
		t.Fatalf("credentials = %v, want configured", credentials)
	}
	preview, _ := credentials["secret_preview"].(string)
	if strings.Contains(preview, "test-secret") {
		t.Fatalf("the secret preview leaked the secret: %q", preview)
	}
}

// TestAuthSwitchChangesTheDefaultAccount covers the dry-run -> confirm cycle
// of the default-account switch.
func TestAuthSwitchChangesTheDefaultAccount(t *testing.T) {
	home := t.TempDir()
	// Two accounts, so there is something to switch to.
	for _, alias := range []string{"first", "second"} {
		setupAccount(t, home, alias)
	}
	dry := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "switch", "--alias", "second", "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "switch", "--alias", "second", "--confirm", token)
	runData := decodeOK(t, run)
	if runData["default_account"] != "second" {
		t.Fatalf("default_account = %v, want second", runData["default_account"])
	}
	if runData["previous_default"] != "first" {
		t.Fatalf("previous_default = %v, want first", runData["previous_default"])
	}
}

// TestAuthSwitchRejectsAnUnknownAccount covers the not-found path.
func TestAuthSwitchRejectsAnUnknownAccount(t *testing.T) {
	home := t.TempDir()
	setupAccount(t, home, "known")
	dry := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "switch", "--alias", "missing", "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "switch", "--alias", "missing", "--confirm", token)
	if run.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3\nstdout: %s", run.ExitCode, run.Stdout)
	}
	envelope := decodeEnvelope(t, run.Stdout)
	if envelope.OK || envelope.Error == nil || envelope.Error.Code != "E_NOT_FOUND" {
		t.Fatalf("want E_NOT_FOUND, got: %s", run.Stdout)
	}
}

// TestAuthLogoutForgetsTheCredential covers the credential removal and the
// cached-token cleanup.
func TestAuthLogoutForgetsTheCredential(t *testing.T) {
	home := t.TempDir()
	setupAccount(t, home, "prod")
	// A cached token for that account must be discarded by the logout.
	decodeOK(t, runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "token", "refresh", "--account", "prod"))

	dry := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "logout", "--alias", "prod", "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "logout", "--alias", "prod", "--confirm", token)
	data := decodeOK(t, run)
	if data["logged_out"] != true {
		t.Fatalf("logged_out = %v, want true", data["logged_out"])
	}
	entry := findAccount(t, data, "prod")
	if entry == nil {
		t.Fatalf("the alias must stay in the roster: %v", data["accounts"])
	}
	if entry["has_app_secret"] != false {
		t.Fatalf("has_app_secret = %v, want false after the logout", entry["has_app_secret"])
	}
	// The cached token is gone as well: the cache file no longer holds an
	// entry for that AppID.
	cache, err := os.ReadFile(filepath.Join(home, ".wechat-mp-cli", "token-cache.json"))
	if err != nil {
		t.Fatalf("reading the token cache: %v", err)
	}
	if strings.Contains(string(cache), "wx-prod") {
		t.Fatalf("the cached token survived the logout: %s", cache)
	}
}

// TestAuthLogoutPurgeRemovesTheAccount covers the --purge variant.
func TestAuthLogoutPurgeRemovesTheAccount(t *testing.T) {
	home := t.TempDir()
	setupAccount(t, home, "prod")
	dry := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "logout", "--alias", "prod", "--purge", "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "logout", "--alias", "prod", "--purge", "--confirm", token)
	data := decodeOK(t, run)
	if findAccount(t, data, "prod") != nil {
		t.Fatalf("the account survived --purge: %v", data["accounts"])
	}
}

// TestAuthLoginWithoutATerminalNeverPrompts asserts a non-interactive caller
// never gets a prompt: the command reports what it needs instead.
func TestAuthLoginWithoutATerminalNeverPrompts(t *testing.T) {
	home := t.TempDir()
	r := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "login")
	if r.ExitCode != 5 {
		t.Fatalf("exit code = %d, want 5\nstdout: %s", r.ExitCode, r.Stdout)
	}
	envelope := decodeEnvelope(t, r.Stdout)
	if envelope.OK || envelope.Error == nil || envelope.Error.Code != "E_CONFIRMATION_REQUIRED" {
		t.Fatalf("want E_CONFIRMATION_REQUIRED, got: %s", r.Stdout)
	}
	if !strings.Contains(envelope.Error.Message, "--dry-run") {
		t.Fatalf("the error should name the dry-run step: %s", envelope.Error.Message)
	}
	if !strings.Contains(envelope.Error.Message, "--alias") {
		t.Fatalf("the error should name the non-interactive flags: %s", envelope.Error.Message)
	}
	// Nothing may have been written to the configuration.
	if _, err := os.Stat(filepath.Join(home, ".wechat-mp-cli", "config.json")); err == nil {
		t.Fatal("a non-interactive login must not write the configuration")
	}
}

// TestAuthLoginWithoutCredentialsIsAUsageError covers the missing-flags path
// of the dry-run step.
func TestAuthLoginWithoutCredentialsIsAUsageError(t *testing.T) {
	home := t.TempDir()
	r := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "auth", "login", "--dry-run")
	if r.ExitCode != 2 {
		t.Fatalf("exit code = %d, want 2\nstdout: %s", r.ExitCode, r.Stdout)
	}
	envelope := decodeEnvelope(t, r.Stdout)
	if envelope.OK || envelope.Error == nil || envelope.Error.Code != "E_USAGE" {
		t.Fatalf("want E_USAGE, got: %s", r.Stdout)
	}
}

// TestAuthLoginVerifiesAndSaves covers the full non-interactive flow: the
// dry-run verifies the credential against the upstream and returns a
// confirm token, the confirm step persists it.
func TestAuthLoginVerifiesAndSaves(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	env := map[string]string{secretEnv: secretValue}

	dry := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "prod", "--app-id", "wx-synthetic", "--secret-env", secretEnv, "--dry-run")
	if dry.ExitCode != 0 {
		t.Fatalf("exit code = %d\nstdout: %s\nstderr: %s", dry.ExitCode, dry.Stdout, dry.Stderr)
	}
	data := decodeOK(t, dry)
	preview, _ := data["preview"].(map[string]any)
	if preview["verified"] != true {
		t.Fatalf("preview = %v, want verified", preview)
	}
	if preview["secret_preview"] == secretValue {
		t.Fatal("the dry-run preview leaked the AppSecret")
	}
	token, _ := data["confirm_token"].(string)
	if strings.TrimSpace(token) == "" {
		t.Fatalf("the dry-run returned no confirm_token: %s", dry.Stdout)
	}

	run := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login", "--confirm", token)
	runData := decodeOK(t, run)
	if runData["signed_in"] != true {
		t.Fatalf("signed_in = %v, want true", runData["signed_in"])
	}
	if runData["account"] != "prod" {
		t.Fatalf("account = %v, want prod", runData["account"])
	}
	// The secret never appears in the output.
	if strings.Contains(run.Stdout, secretValue) {
		t.Fatalf("the output leaked the AppSecret: %s", run.Stdout)
	}
	// The account is in the roster afterwards.
	list := decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "list"))
	entry := findAccount(t, list, "prod")
	if entry == nil {
		t.Fatalf("the signed-in account is missing from the roster: %v", list["accounts"])
	}
	if entry["has_app_secret"] != true {
		t.Fatal("the signed-in account has no stored credential")
	}
}

// TestAuthLoginKeepsTheDefaultAccount asserts signing in does not silently
// repoint the default account.
func TestAuthLoginKeepsTheDefaultAccount(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	env := map[string]string{secretEnv: secretValue}

	setupAccount(t, home, "existing")
	dry := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "second", "--app-id", "wx-second", "--secret-env", secretEnv, "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login", "--confirm", token)
	data := decodeOK(t, run)
	if data["default_account"] != "existing" {
		t.Fatalf("default_account = %v, want existing (signing in must not repoint it)", data["default_account"])
	}
	if data["made_default"] != false {
		t.Fatalf("made_default = %v, want false", data["made_default"])
	}
}

// TestAuthLoginPromotesTheDefaultWithTheFlag covers --default.
func TestAuthLoginPromotesTheDefaultWithTheFlag(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	env := map[string]string{secretEnv: secretValue}

	setupAccount(t, home, "existing")
	dry := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "second", "--app-id", "wx-second", "--secret-env", secretEnv, "--default", "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login", "--confirm", token)
	data := decodeOK(t, run)
	if data["default_account"] != "second" {
		t.Fatalf("default_account = %v, want second", data["default_account"])
	}
	if data["made_default"] != true {
		t.Fatalf("made_default = %v, want true", data["made_default"])
	}
}

// TestAuthLoginReportsTheObservedIPOn40164 is the core of the allowlist
// diagnostics: the address WeChat observed must be surfaced, and the
// credentials of an existing account must survive the failure.
func TestAuthLoginReportsTheObservedIPOn40164(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: whitelistBody})
	env := map[string]string{secretEnv: secretValue}
	setupAccount(t, home, "prod")

	r := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "prod", "--app-id", "wx-synthetic", "--secret-env", secretEnv, "--dry-run")
	if r.ExitCode != 4 {
		t.Fatalf("exit code = %d, want 4\nstdout: %s", r.ExitCode, r.Stdout)
	}
	envelope := decodeEnvelope(t, r.Stdout)
	if envelope.OK || envelope.Error == nil {
		t.Fatalf("want an error envelope, got: %s", r.Stdout)
	}
	if envelope.Error.Code != "E_FORBIDDEN" {
		t.Fatalf("error code = %q, want E_FORBIDDEN", envelope.Error.Code)
	}
	if envelope.Error.Retryable {
		t.Fatal("a blocked IP is not retryable without an allowlist change")
	}
	if got := envelope.Error.Details["observed_source_ip"]; got != "203.0.113.45" {
		t.Fatalf("observed_source_ip = %v, want 203.0.113.45", got)
	}
	if got := envelope.Error.Details["console_url"]; got != "https://developers.weixin.qq.com/console" {
		t.Fatalf("console_url = %v", got)
	}
	if got, _ := envelope.Error.Details["remediation"].(string); !strings.Contains(got, "allowlist") {
		t.Fatalf("remediation = %v", envelope.Error.Details["remediation"])
	}

	// The previous credential of the account survived the failed sign-in.
	list := decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "list"))
	entry := findAccount(t, list, "prod")
	if entry == nil {
		t.Fatalf("the prod account is missing from the roster: %v", list["accounts"])
	}
	if entry["has_app_secret"] != true {
		t.Fatal("a failed sign-in must preserve the previous credential")
	}
}

// TestAuthLoginReportsNoIPWhenWeChatDoesNotNameOne asserts the CLI never
// invents an address: a malformed one is reported as unknown.
func TestAuthLoginReportsNoIPWhenWeChatDoesNotNameOne(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: malformedWhitelistBody})
	env := map[string]string{secretEnv: secretValue}

	r := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "prod", "--app-id", "wx-synthetic", "--secret-env", secretEnv, "--dry-run")
	if r.ExitCode != 4 {
		t.Fatalf("exit code = %d, want 4\nstdout: %s", r.ExitCode, r.Stdout)
	}
	envelope := decodeEnvelope(t, r.Stdout)
	if envelope.Error == nil {
		t.Fatalf("want an error envelope, got: %s", r.Stdout)
	}
	if got, ok := envelope.Error.Details["observed_source_ip"]; !ok || got != nil {
		t.Fatalf("observed_source_ip = %v, want null when WeChat named no valid address", got)
	}
	if _, ok := envelope.Error.Details["observed_source_ip_note"]; !ok {
		t.Fatal("the error should explain that no address was returned")
	}
}

// TestAuthLoginReportsInvalidCredentials covers the credential-rejection path.
func TestAuthLoginReportsInvalidCredentials(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: `{"errcode":40001,"errmsg":"invalid credential"}`})
	env := map[string]string{secretEnv: secretValue}

	r := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "prod", "--app-id", "wx-synthetic", "--secret-env", secretEnv, "--dry-run")
	if r.ExitCode != 4 {
		t.Fatalf("exit code = %d, want 4\nstdout: %s", r.ExitCode, r.Stdout)
	}
	envelope := decodeEnvelope(t, r.Stdout)
	if envelope.Error == nil || envelope.Error.Code != "E_AUTH" {
		t.Fatalf("want E_AUTH, got: %s", r.Stdout)
	}
}

// TestAuthLoginTimesOut covers the timeout path.
func TestAuthLoginTimesOut(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK, delay: 3 * time.Second})
	env := map[string]string{secretEnv: secretValue}

	r := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "prod", "--app-id", "wx-synthetic", "--secret-env", secretEnv, "--timeout", "300ms", "--dry-run")
	if r.ExitCode != 8 {
		t.Fatalf("exit code = %d, want 8\nstdout: %s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	envelope := decodeEnvelope(t, r.Stdout)
	if envelope.Error == nil || envelope.Error.Code != "E_TIMEOUT" {
		t.Fatalf("want E_TIMEOUT, got: %s", r.Stdout)
	}
	if !envelope.Error.Retryable {
		t.Fatal("a timeout is retryable")
	}
}

// TestAuthLoginUsesTheSameProxyPath asserts the verification request leaves
// through the configured proxy, exactly like a business API call.
func TestAuthLoginUsesTheSameProxyPath(t *testing.T) {
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	proxy, hits := newForwardProxy(t)

	home := t.TempDir()
	env := map[string]string{
		secretEnv:                 secretValue,
		"WECHAT_MP_CLI_API_PROXY": proxy.URL,
	}
	r := runCLIWithoutEnvCredentials(home, upstream.URL, env, "--format", "json", "auth", "login",
		"--alias", "prod", "--app-id", "wx-synthetic", "--secret-env", secretEnv, "--dry-run")
	if r.ExitCode != 0 {
		t.Fatalf("exit code = %d\nstdout: %s\nstderr: %s", r.ExitCode, r.Stdout, r.Stderr)
	}
	if hits() == 0 {
		t.Fatal("the verification request did not go through the configured proxy")
	}
}

// TestDoctorNetworkReportsTheAllowlistState covers the network probe.

// TestBusinessCommandsUseThePerAccountProxy asserts a per-account proxy is
// the egress path of that account's business calls — not only of the sign-in
// verification. A token fetched through one path and a request sent through
// another would come from two different source IPs, and only one of them can
// be allowlisted.
func TestBusinessCommandsUseThePerAccountProxy(t *testing.T) {
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	proxy, hits := newForwardProxy(t)
	home := t.TempDir()

	// The account carries its own proxy override.
	dry := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "setup", "account", "add",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", "synthetic-secret",
		"--proxy", proxy.URL, "--dry-run")
	token := confirmToken(t, dry)
	decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "setup", "account", "add",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", "synthetic-secret",
		"--proxy", proxy.URL, "--confirm", token))

	before := hits()
	decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "draft", "count", "--account", "proxied"))
	if hits() <= before {
		t.Fatal("the business call did not go through the per-account proxy")
	}

	// The proxy is reported for that account and for nobody else.
	status := decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "auth", "status"))
	accounts, _ := status["accounts"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("accounts = %v, want one", accounts)
	}
	entry, _ := accounts[0].(map[string]any)
	if entry["api_proxy"] != proxy.URL {
		t.Fatalf("api_proxy = %v, want the per-account override", entry["api_proxy"])
	}
}

// newForwardProxy starts an HTTP forward proxy that counts the requests it
// relays.
func newForwardProxy(t *testing.T) (*httptest.Server, func() int) {
	t.Helper()
	var counter atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter.Add(1)
		outbound, err := http.NewRequest(r.Method, r.URL.String(), r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(outbound)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for key, values := range resp.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write([]byte(tokenOK))
	}))
	t.Cleanup(proxy.Close)
	return proxy, func() int { return int(counter.Load()) }
}

// newAuthenticatedForwardProxy starts an HTTP forward proxy that requires
// proxy credentials. A request that lost the password is rejected with 407,
// so a round-trip that drops it is visible instead of silent.
func newAuthenticatedForwardProxy(t *testing.T, username, password string) (*httptest.Server, func() int) {
	t.Helper()
	var counter atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter.Add(1)
		encoded, ok := strings.CutPrefix(r.Header.Get("Proxy-Authorization"), "Basic ")
		if !ok {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		user, pass, _ := strings.Cut(string(decoded), ":")
		if user != username || pass != password {
			w.WriteHeader(http.StatusProxyAuthRequired)
			return
		}
		outbound, err := http.NewRequest(r.Method, r.URL.String(), r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		resp, err := http.DefaultTransport.RoundTrip(outbound)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		for key, values := range resp.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write([]byte(tokenOK))
	}))
	t.Cleanup(proxy.Close)
	return proxy, func() int { return int(counter.Load()) }
}

func TestDoctorNetworkReportsTheAllowlistState(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: whitelistBody})
	r := runCLIAt(home, upstream.URL, nil, "--format", "json", "doctor", "--network")
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network == nil {
		t.Fatalf("doctor --network returned no network block: %s", r.Stdout)
	}
	if network["whitelist_state"] != "blocked" {
		t.Fatalf("whitelist_state = %v, want blocked", network["whitelist_state"])
	}
	if network["observed_source_ip"] != "203.0.113.45" {
		t.Fatalf("observed_source_ip = %v, want 203.0.113.45", network["observed_source_ip"])
	}
	if network["console_url"] != "https://developers.weixin.qq.com/console" {
		t.Fatalf("console_url = %v", network["console_url"])
	}
	// The check itself must fail with an actionable fix.
	var found bool
	checks, _ := data["checks"].([]any)
	for _, item := range checks {
		check, _ := item.(map[string]any)
		if check["check"] == "network" {
			found = true
			if check["status"] != "fail" {
				t.Fatalf("the network check status = %v, want fail", check["status"])
			}
			if fix, _ := check["fix"].(string); !strings.Contains(fix, "allowlist") {
				t.Fatalf("the network check fix = %v", check["fix"])
			}
		}
	}
	if !found {
		t.Fatal("doctor --network did not report a network check")
	}
}

// TestDoctorNetworkReportsNotBlockedWhenTheAPIAnswers covers the reachable
// path: WeChat answered with a business error instead of an allowlist
// rejection, so the caller IP was not rejected.
func TestDoctorNetworkReportsNotBlockedWhenTheAPIAnswers(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: `{"errcode":41001,"errmsg":"access_token missing"}`})
	r := runCLIAt(home, upstream.URL, nil, "--format", "json", "doctor", "--network")
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network["reachable"] != true {
		t.Fatalf("reachable = %v, want true", network["reachable"])
	}
	if network["whitelist_state"] != "not_blocked" {
		t.Fatalf("whitelist_state = %v, want not_blocked", network["whitelist_state"])
	}
	if _, ok := network["observed_source_ip"]; ok {
		t.Fatal("no source IP may be claimed when WeChat did not return one")
	}
}

// TestDoctorNetworkReportsUnknownWithoutCredentials is the regression for the
// P2 review finding: a credential-free probe cannot prove the allowlist
// passed, so the state must stay unknown and the check must not pass.
//
// The operator would otherwise allowlist nothing and still believe the
// account is ready to sign in.
func TestDoctorNetworkReportsUnknownWithoutCredentials(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: `{"errcode":41001,"errmsg":"access_token missing"}`})
	// No environment credentials and no configured account: the probe
	// carries no AppID at all.
	r := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "doctor", "--network")
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network == nil {
		t.Fatalf("doctor --network returned no network block: %s", r.Stdout)
	}
	if network["whitelist_state"] != "unknown" {
		t.Fatalf("whitelist_state = %v, want unknown", network["whitelist_state"])
	}
	if network["whitelist_probe"] != "anonymous" {
		t.Fatalf("whitelist_probe = %v, want anonymous", network["whitelist_probe"])
	}
	checks, _ := data["checks"].([]any)
	for _, item := range checks {
		check, _ := item.(map[string]any)
		if check["check"] == "network" && check["status"] == "pass" {
			t.Fatalf("the network check passed without evidence: %v", check)
		}
	}
}

// TestDoctorNetworkProvesTheAllowlistWithCredentials asserts the conclusive
// verdict: a credentialed request that succeeds proves the caller IP is
// allowlisted.
func TestDoctorNetworkProvesTheAllowlistWithCredentials(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	r := runCLIAt(home, upstream.URL, nil, "--format", "json", "doctor", "--network")
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network["whitelist_state"] != "allowed" {
		t.Fatalf("whitelist_state = %v, want allowed", network["whitelist_state"])
	}
	if network["whitelist_probe"] != "credentialed" {
		t.Fatalf("whitelist_probe = %v, want credentialed", network["whitelist_probe"])
	}
	checks, _ := data["checks"].([]any)
	for _, item := range checks {
		check, _ := item.(map[string]any)
		if check["check"] == "network" && check["status"] != "pass" {
			t.Fatalf("the network check status = %v, want pass", check["status"])
		}
	}
}

// TestDoctorNetworkDoesNotCreditAnotherAccountsCredential is the regression
// for the P2 review finding: an explicit --app-id that is not the account's
// app_id must not be judged with that account's credential.
//
// The credentialed probe of the configured account says nothing about another
// app_id's allowlist, so the verdict must stay unproven.
func TestDoctorNetworkDoesNotCreditAnotherAccountsCredential(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	// The harness credentials belong to another app_id than the one the
	// probe judges.
	r := runCLIAt(home, upstream.URL, nil, "--format", "json", "doctor", "--network", "--app-id", "wx-other")
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network == nil {
		t.Fatalf("doctor --network returned no network block: %s", r.Stdout)
	}
	if network["app_id"] != "wx-other" {
		t.Fatalf("app_id = %v, want the requested one", network["app_id"])
	}
	if network["whitelist_state"] == "allowed" {
		t.Fatalf("another app_id was credited with the account's credential: %s", r.Stdout)
	}
	if network["whitelist_probe"] == "credentialed" {
		t.Fatalf("the credentialed probe ran for another app_id: %s", r.Stdout)
	}
}

// TestDoctorNetworkClearsTheStaleErrorOnACredentialedSuccess is the
// regression for the P3 review finding: the credential-free probe fails with a
// business error and the credentialed probe then succeeds, so the diagnostic
// must not report the first stage's errcode/errmsg next to a passed verdict.
//
// A machine consumer that reads errcode would otherwise treat a working
// account as failed.
func TestDoctorNetworkClearsTheStaleErrorOnACredentialedSuccess(t *testing.T) {
	home := t.TempDir()
	// The credential-free probe answers with a business error, the
	// credentialed token request with a token.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/stable_token") {
			_, _ = w.Write([]byte(tokenOK))
			return
		}
		_, _ = w.Write([]byte(`{"errcode":41002,"errmsg":"appid missing"}`))
	}))
	defer upstream.Close()

	r := runCLIAt(home, upstream.URL, nil, "--format", "json", "doctor", "--network")
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network == nil {
		t.Fatalf("doctor --network returned no network block: %s", r.Stdout)
	}
	if network["whitelist_state"] != "allowed" {
		t.Fatalf("whitelist_state = %v, want allowed", network["whitelist_state"])
	}
	if _, ok := network["errcode"]; ok {
		t.Fatalf("the diagnostic carries a stale errcode next to a passed verdict: %s", r.Stdout)
	}
	if _, ok := network["errmsg"]; ok {
		t.Fatalf("the diagnostic carries a stale errmsg next to a passed verdict: %s", r.Stdout)
	}
}

// TestAccountRosterNeverPrintsTheProxyPassword is the regression for the P1
// review finding: a proxy URL may carry a password, and the roster is
// printed to stdout.
func TestAccountRosterNeverPrintsTheProxyPassword(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	const proxyPassword = "synthetic-proxy-password"
	proxyURL := "http://user:" + proxyPassword + "@127.0.0.1:9090"

	dry := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "setup", "account", "add",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", "synthetic-secret",
		"--proxy", proxyURL, "--dry-run")
	if strings.Contains(dry.Stdout, proxyPassword) {
		t.Fatalf("the dry-run preview leaked the proxy password: %s", dry.Stdout)
	}
	token := confirmToken(t, dry)
	added := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "setup", "account", "add",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", "synthetic-secret",
		"--proxy", proxyURL, "--confirm", token)
	decodeOK(t, added)
	if strings.Contains(added.Stdout, proxyPassword) {
		t.Fatalf("the account add result leaked the proxy password: %s", added.Stdout)
	}
	for _, args := range [][]string{
		{"auth", "list"},
		{"auth", "status"},
		{"setup", "account", "list"},
		{"setup", "proxy", "status"},
		{"context"},
	} {
		r := runCLIWithoutEnvCredentials(home, upstream.URL, nil, append([]string{"--format", "json"}, args...)...)
		if strings.Contains(r.Stdout, proxyPassword) {
			t.Fatalf("%v leaked the proxy password: %s", args, r.Stdout)
		}
	}
}

// TestConfigOnDiskHoldsNoSecret asserts the at-rest contract (SEC-SPEC §4):
// the configuration holds no secret in clear text, and the e2e run uses the
// machine-bound encrypted file rather than the OS keyring — whose macOS
// backend shells out to /usr/bin/security and blocks forever when HOME has
// no login keychain.
func TestConfigOnDiskHoldsNoSecret(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	const proxyPassword = "synthetic-proxy-password"
	const appSecret = "synthetic-app-secret"
	proxyURL := "http://user:" + proxyPassword + "@127.0.0.1:9090"

	dry := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "setup", "account", "add",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", appSecret,
		"--proxy", proxyURL, "--dry-run")
	token := confirmToken(t, dry)
	added := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "setup", "account", "add",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", appSecret,
		"--proxy", proxyURL, "--confirm", token)
	decodeOK(t, added)

	raw, err := os.ReadFile(filepath.Join(home, ".wechat-mp-cli", "config.json"))
	if err != nil {
		t.Fatalf("reading the config: %v", err)
	}
	body := string(raw)
	for _, value := range []string{appSecret, proxyPassword} {
		if strings.Contains(body, value) {
			t.Fatalf("the config file holds %q in clear text: %s", value, body)
		}
	}
	if !strings.Contains(body, `"secret_storage": "encrypted-file"`) {
		t.Fatalf("the e2e run must not use the OS keyring: %s", body)
	}
	if !strings.Contains(body, "proxy_password_enc") {
		t.Fatalf("the proxy password is not encrypted at rest: %s", body)
	}
	// The host and the port stay readable: only the password is a secret.
	if !strings.Contains(body, "127.0.0.1:9090") {
		t.Fatalf("the proxy host should stay readable: %s", body)
	}

	// The encrypted secret still works: the roster reports the account as
	// configured and names the backend that holds it.
	listed := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "auth", "list")
	entry := findAccount(t, decodeOK(t, listed), "proxied")
	if entry == nil {
		t.Fatalf("the account is missing from the roster: %s", listed.Stdout)
	}
	if entry["has_app_secret"] != true {
		t.Fatalf("the account has no secret after the round-trip: %s", listed.Stdout)
	}
	if entry["secret_storage"] != "encrypted-file" {
		t.Fatalf("secret_storage = %v, want encrypted-file", entry["secret_storage"])
	}
}

// TestAuthenticatedProxySurvivesTheEncryptedRoundTrip asserts the whole
// chain for a proxy that requires credentials: the password is encrypted on
// disk — in the staged record and in the configuration — and still reaches
// the transport, so the account keeps working through its authenticated proxy.
func TestAuthenticatedProxySurvivesTheEncryptedRoundTrip(t *testing.T) {
	upstream := newUpstream(t, upstreamResponse{body: tokenOK})
	const username = "proxyuser"
	const password = "synthetic-proxy-password"
	proxy, hits := newAuthenticatedForwardProxy(t, username, password)
	home := t.TempDir()
	proxyURL := "http://" + username + ":" + password + "@" + strings.TrimPrefix(proxy.URL, "http://")

	dry := runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "auth", "login",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", "synthetic-secret",
		"--proxy", proxyURL, "--dry-run")
	if strings.Contains(dry.Stdout, password) {
		t.Fatalf("the dry-run preview leaked the proxy password: %s", dry.Stdout)
	}
	token := confirmToken(t, dry)
	// The verification itself authenticates against the proxy, so the
	// password in the URL works.
	if hits() == 0 {
		t.Fatal("the verification did not go through the authenticated proxy")
	}

	// The staged record holds the password encrypted.
	staged, err := os.ReadFile(filepath.Join(home, ".wechat-mp-cli", "pending-login.json"))
	if err != nil {
		t.Fatalf("reading the staged record: %v", err)
	}
	if strings.Contains(string(staged), password) {
		t.Fatalf("the staged record holds the proxy password in clear text: %s", staged)
	}
	if !strings.Contains(string(staged), "proxy_password_enc") {
		t.Fatalf("the staged record has no encrypted proxy password: %s", staged)
	}

	decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "auth", "login",
		"--alias", "proxied", "--app-id", "wx-proxied", "--secret", "synthetic-secret",
		"--proxy", proxyURL, "--confirm", token))

	// The account keeps the proxy after the round-trip, and the business
	// call still authenticates against it: the password was not lost on the
	// way through the encrypted configuration.
	before := hits()
	decodeOK(t, runCLIWithoutEnvCredentials(home, upstream.URL, nil, "--format", "json", "draft", "count", "--account", "proxied"))
	if hits() <= before {
		t.Fatal("the business call did not go through the authenticated proxy")
	}
}

// TestDoctorNetworkSeparatesThePublicLookup asserts the optional generic
// public-address lookup is reported separately from the WeChat-observed one.
func TestDoctorNetworkSeparatesThePublicLookup(t *testing.T) {
	home := t.TempDir()
	upstream := newUpstream(t, upstreamResponse{body: whitelistBody})
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.9"))
	}))
	defer public.Close()

	r := runCLIAt(home, upstream.URL, nil, "--format", "json", "doctor", "--network",
		"--public-ip", "--public-ip-url", public.URL)
	data := decodeOK(t, r)
	network, _ := data["network"].(map[string]any)
	if network["observed_source_ip"] != "203.0.113.45" {
		t.Fatalf("observed_source_ip = %v, want the address WeChat named", network["observed_source_ip"])
	}
	if network["public_ip"] != "198.51.100.9" {
		t.Fatalf("public_ip = %v, want the generic lookup result", network["public_ip"])
	}
	if network["public_ip_source"] != public.URL {
		t.Fatalf("public_ip_source = %v", network["public_ip_source"])
	}
}

// findAccount returns the roster entry of one alias.
func findAccount(t *testing.T, list map[string]any, alias string) map[string]any {
	t.Helper()
	accounts, _ := list["accounts"].([]any)
	for _, item := range accounts {
		entry, _ := item.(map[string]any)
		if entry["alias"] == alias {
			return entry
		}
	}
	return nil
}

// setupAccount adds an account with a synthetic credential.
func setupAccount(t *testing.T, home, alias string) {
	t.Helper()
	dry := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "setup", "account", "add",
		"--alias", alias, "--app-id", "wx-"+alias, "--secret", "synthetic-secret-"+alias, "--dry-run")
	token := confirmToken(t, dry)
	run := runCLIWithoutEnvCredentials(home, mockURL, nil, "--format", "json", "setup", "account", "add",
		"--alias", alias, "--app-id", "wx-"+alias, "--secret", "synthetic-secret-"+alias, "--confirm", token)
	decodeOK(t, run)
}

// confirmToken extracts the confirm token from a dry-run result.
func confirmToken(t *testing.T, r cmdResult) string {
	t.Helper()
	data := decodeOK(t, r)
	token, _ := data["confirm_token"].(string)
	if strings.TrimSpace(token) == "" {
		t.Fatalf("no confirm_token in the dry-run: %s", r.Stdout)
	}
	return token
}
