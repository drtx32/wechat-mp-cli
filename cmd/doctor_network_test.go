package cmd

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
)

// doctorUpstream starts a mock WeChat API that always answers with body.
func doctorUpstream(t *testing.T, body string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// doctorStagedUpstream starts a mock WeChat API that answers the two probe
// stages of `doctor --network` separately: the credential-free probe with
// probeBody and the credentialed token request with credentialBody.
func doctorStagedUpstream(t *testing.T, probeBody, credentialBody string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body := probeBody
		if strings.HasPrefix(r.URL.Path, "/cgi-bin/stable_token") {
			body = credentialBody
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server
}

// TestDoctorNetworkNeverClaimsTheAllowlistPassedFromACredentialFreeProbe is
// the regression for the P2 review finding: a probe that carries no AppID
// cannot prove that the IP allowlist passed, so it must not report a passed
// verdict.
//
// The CLI must never let an unproven allowlist look like a working one: the
// operator would allowlist nothing and still believe the account is ready.
func TestDoctorNetworkNeverClaimsTheAllowlistPassedFromACredentialFreeProbe(t *testing.T) {
	upstream := doctorUpstream(t, `{"errcode":41001,"errmsg":"access_token missing"}`)
	// No account, no AppID: the probe is fully anonymous.
	cfg := &config.Config{APIBase: upstream.URL}

	check, diag := checkNetwork(cfg)
	if diag.WhitelistState != "unknown" {
		t.Fatalf("whitelist_state = %q, want unknown", diag.WhitelistState)
	}
	if diag.WhitelistProbe != "anonymous" {
		t.Fatalf("whitelist_probe = %q, want anonymous", diag.WhitelistProbe)
	}
	if check.Status == "pass" {
		t.Fatalf("the network check passed on an unproven allowlist: %+v", check)
	}
	if diag.Reachable != true {
		t.Fatalf("reachable = %v, want true", diag.Reachable)
	}
}

// TestDoctorNetworkProvesTheAllowlistWithACredentialedRequest asserts the
// only verdict that says "allowed" comes from a request that carried the
// AppID and the secret.
func TestDoctorNetworkProvesTheAllowlistWithACredentialedRequest(t *testing.T) {
	upstream := doctorUpstream(t, `{"access_token":"synthetic-token","expires_in":7200}`)
	cfg := &config.Config{
		APIBase:        upstream.URL,
		DefaultAccount: "prod",
		Accounts: []config.Account{{
			Alias: "prod", AppID: "wx1", AppSecret: "synthetic-secret", Source: "config",
		}},
	}

	check, diag := checkNetwork(cfg)
	if diag.WhitelistState != "allowed" {
		t.Fatalf("whitelist_state = %q, want allowed", diag.WhitelistState)
	}
	if diag.WhitelistProbe != "credentialed" {
		t.Fatalf("whitelist_probe = %q, want credentialed", diag.WhitelistProbe)
	}
	if check.Status != "pass" {
		t.Fatalf("the network check status = %q, want pass", check.Status)
	}
}

// TestDoctorNetworkReportsABlockedCallerIP asserts the conclusive rejection
// still works and names the address to allowlist.
func TestDoctorNetworkReportsABlockedCallerIP(t *testing.T) {
	upstream := doctorUpstream(t, `{"errcode":40164,"errmsg":"invalid ip 203.0.113.45 not in whitelist"}`)
	cfg := &config.Config{
		APIBase:        upstream.URL,
		DefaultAccount: "prod",
		Accounts: []config.Account{{
			Alias: "prod", AppID: "wx1", AppSecret: "synthetic-secret", Source: "config",
		}},
	}

	check, diag := checkNetwork(cfg)
	if diag.WhitelistState != "blocked" {
		t.Fatalf("whitelist_state = %q, want blocked", diag.WhitelistState)
	}
	if diag.ObservedSourceIP != "203.0.113.45" {
		t.Fatalf("observed_source_ip = %q, want the address WeChat named", diag.ObservedSourceIP)
	}
	if check.Status != "fail" {
		t.Fatalf("the network check status = %q, want fail", check.Status)
	}
}

// TestDoctorNetworkDoesNotPassOnARefusedCredential asserts a credentialed
// request that WeChat refuses on the credential (not on the address) proves
// the allowlist did not reject the caller, but it is not a passed check: the
// account still cannot sign in.
func TestDoctorNetworkDoesNotPassOnARefusedCredential(t *testing.T) {
	upstream := doctorUpstream(t, `{"errcode":40013,"errmsg":"invalid appid"}`)
	cfg := &config.Config{
		APIBase:        upstream.URL,
		DefaultAccount: "prod",
		Accounts: []config.Account{{
			Alias: "prod", AppID: "wx1", AppSecret: "synthetic-secret", Source: "config",
		}},
	}

	check, diag := checkNetwork(cfg)
	if diag.WhitelistState != "not_blocked" {
		t.Fatalf("whitelist_state = %q, want not_blocked", diag.WhitelistState)
	}
	if check.Status == "pass" {
		t.Fatalf("the network check passed although the credential was refused: %+v", check)
	}
}

// TestDoctorNetworkDoesNotCreditAnotherAccountsCredential is the regression
// for the P2 review finding: an explicit --app-id that is not the resolved
// account's app_id must not be judged with that account's credential.
//
// The credentialed probe of account A says nothing about B's allowlist — and
// it leaves through A's own egress path, so crediting it to B would report
// an allowlist state nobody verified.
func TestDoctorNetworkDoesNotCreditAnotherAccountsCredential(t *testing.T) {
	// The account's proxy records what goes through it. The credentialed
	// probe would leave through the same path, so the recording proves
	// whether it ran at all.
	var mu sync.Mutex
	var paths []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errcode":41002,"errmsg":"appid missing"}`))
	}))
	t.Cleanup(proxy.Close)

	cfg := &config.Config{
		// Unroutable on purpose: the account's proxy answers every request,
		// so nothing ever reaches a real endpoint.
		APIBase:        "http://127.0.0.1:1",
		DefaultAccount: "prod",
		Accounts: []config.Account{{
			Alias: "prod", AppID: "wx-account", AppSecret: "synthetic-secret",
			Source: "config", Proxy: proxy.URL,
		}},
	}
	previous := doctorNetworkFlags.appID
	doctorNetworkFlags.appID = "wx-other"
	t.Cleanup(func() { doctorNetworkFlags.appID = previous })

	check, diag := checkNetwork(cfg)
	if diag.AppID != "wx-other" {
		t.Fatalf("app_id = %q, want the requested one", diag.AppID)
	}
	if diag.WhitelistState == whitelistStateAllowed {
		t.Fatalf("another app_id was credited with this account's credential: %+v", diag)
	}
	if diag.WhitelistProbe == whitelistProbeCredentialed {
		t.Fatalf("the credentialed probe ran for another app_id: %+v", diag)
	}
	if check.Status == "pass" {
		t.Fatalf("the check passed on another app_id's behalf: %+v", check)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, path := range paths {
		if strings.Contains(path, "/cgi-bin/stable_token") {
			t.Fatalf("the credentialed probe ran for another app_id: %v", paths)
		}
	}
}

// TestDoctorNetworkStillVerifiesTheAccountWithItsOwnAppID is the positive
// control: an --app-id that IS the account's app_id keeps the credentialed
// probe, and the account is verified as before.
func TestDoctorNetworkStillVerifiesTheAccountWithItsOwnAppID(t *testing.T) {
	upstream := doctorStagedUpstream(t,
		`{"errcode":41002,"errmsg":"appid missing"}`,
		`{"access_token":"synthetic-token","expires_in":7200}`)
	cfg := &config.Config{
		APIBase:        upstream.URL,
		DefaultAccount: "prod",
		Accounts: []config.Account{{
			Alias: "prod", AppID: "wx-account", AppSecret: "synthetic-secret", Source: "config",
		}},
	}
	previous := doctorNetworkFlags.appID
	doctorNetworkFlags.appID = "wx-account"
	t.Cleanup(func() { doctorNetworkFlags.appID = previous })

	check, diag := checkNetwork(cfg)
	if diag.WhitelistState != whitelistStateAllowed {
		t.Fatalf("whitelist_state = %q, want allowed", diag.WhitelistState)
	}
	if diag.WhitelistProbe != whitelistProbeCredentialed {
		t.Fatalf("whitelist_probe = %q, want credentialed", diag.WhitelistProbe)
	}
	if check.Status != "pass" {
		t.Fatalf("the network check status = %q, want pass", check.Status)
	}
}

// TestDoctorNetworkClearsTheStaleErrorOnACredentialedSuccess is the
// regression for the P3 review finding: when the credentialed probe succeeds,
// the error fields of the earlier, credential-free stage must not survive.
//
// The diagnostic would otherwise report `whitelist_state: "allowed"` next to
// an errcode from the probe that preceded it, and a machine consumer that
// reads errcode would treat a working account as failed.
func TestDoctorNetworkClearsTheStaleErrorOnACredentialedSuccess(t *testing.T) {
	upstream := doctorStagedUpstream(t,
		`{"errcode":41002,"errmsg":"appid missing"}`,
		`{"access_token":"synthetic-token","expires_in":7200}`)
	cfg := &config.Config{
		APIBase:        upstream.URL,
		DefaultAccount: "prod",
		Accounts: []config.Account{{
			Alias: "prod", AppID: "wx1", AppSecret: "synthetic-secret", Source: "config",
		}},
	}

	check, diag := checkNetwork(cfg)
	if diag.WhitelistState != "allowed" {
		t.Fatalf("whitelist_state = %q, want allowed", diag.WhitelistState)
	}
	if check.Status != "pass" {
		t.Fatalf("the network check status = %q, want pass", check.Status)
	}
	if diag.ErrCode != 0 {
		t.Fatalf("errcode = %d, want it cleared with the successful credentialed probe", diag.ErrCode)
	}
	if diag.ErrMsg != "" {
		t.Fatalf("errmsg = %q, want it cleared with the successful credentialed probe", diag.ErrMsg)
	}
}

// TestDoctorNetworkKeepsTheProxyPasswordOut asserts the diagnostic never
// prints a proxy password.
func TestDoctorNetworkKeepsTheProxyPasswordOut(t *testing.T) {
	upstream := doctorUpstream(t, `{"errcode":41001,"errmsg":"access_token missing"}`)
	cfg := &config.Config{
		APIBase:  upstream.URL,
		APIProxy: "http://user:synthetic-proxy-password@127.0.0.1:8080",
	}

	_, diag := checkNetwork(cfg)
	if diag.APIProxy == "" {
		t.Fatal("the effective proxy was not reported")
	}
	if got := diag.APIProxy; strings.Contains(got, "synthetic-proxy-password") {
		t.Fatalf("the diagnostic leaked the proxy password: %q", got)
	}
}
