package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/spf13/cobra"
)

// Network diagnostics.
//
// `doctor --network` answers the two questions that block a first sign-in:
// can this machine reach the WeChat API at all, and is the address WeChat
// sees allowlisted? The second question is answered ONLY from what WeChat
// returns — the CLI never substitutes a generic "what is my IP" lookup for
// the address WeChat observed, because only the latter can be allowlisted.
//
// The allowlist verdict is graded by the evidence behind it:
//
//	blocked     - conclusive. WeChat returned 40164 for a request that carried
//	              the AppID, so the caller IP is not in that AppID's allowlist.
//	not_blocked - conclusive. A request that carried the AppID was NOT rejected
//	              by the allowlist; it failed later (usually on the credential).
//	allowed     - conclusive. A credentialed request succeeded.
//	unknown     - no verdict. The request carried no AppID, so WeChat
//	              evaluated no allowlist at all and cannot answer the question.
//
// A credential-free probe therefore NEVER yields "allowed": without an AppID
// there is no allowlist to evaluate, so such a probe only proves that the
// network path works.

var doctorNetworkFlags = struct {
	network      bool
	appID        string
	publicIP     bool
	publicIPURL  string
	networkTimeo time.Duration
}{
	publicIPURL:  "https://api.ipify.org",
	networkTimeo: 10 * time.Second,
}

// Allowlist states reported in the whitelist_state field.
const (
	whitelistStateBlocked    = "blocked"
	whitelistStateNotBlocked = "not_blocked"
	whitelistStateAllowed    = "allowed"
	whitelistStateUnknown    = "unknown"
)

// Probe modes reported in the whitelist_probe field: they name the evidence
// the verdict rests on.
const (
	// whitelistProbeAnonymous sent neither AppID nor secret.
	whitelistProbeAnonymous = "anonymous"
	// whitelistProbeAppID sent the AppID but no secret.
	whitelistProbeAppID = "appid"
	// whitelistProbeCredentialed sent the AppID and the secret.
	whitelistProbeCredentialed = "credentialed"
)

// networkDiagnostics is the structured result of the network probe.
type networkDiagnostics struct {
	APIBase         string `json:"api_base"`
	APIProxy        string `json:"api_proxy"`
	APIProxyEnabled bool   `json:"api_proxy_enabled"`
	Account         string `json:"account,omitempty"`
	// AppID is the account whose IP allowlist the probe judged. It is empty
	// when the probe ran anonymously.
	AppID string `json:"app_id,omitempty"`
	// Reachable reports that WeChat answered at all.
	Reachable bool `json:"reachable"`
	// WhitelistState is the graded verdict; see the constants above.
	WhitelistState string `json:"whitelist_state"`
	// WhitelistProbe names the evidence the verdict rests on.
	WhitelistProbe string `json:"whitelist_probe"`
	ErrCode        int    `json:"errcode,omitempty"`
	ErrMsg         string `json:"errmsg,omitempty"`
	// ObservedSourceIP is the address WeChat itself reported. It is empty
	// unless WeChat returned one — never a generic lookup result.
	ObservedSourceIP string `json:"observed_source_ip,omitempty"`
	// PublicIP is the optional generic public-address lookup. It is clearly
	// separate from ObservedSourceIP and is never presented as the address
	// to allowlist.
	PublicIP       string `json:"public_ip,omitempty"`
	PublicIPSource string `json:"public_ip_source,omitempty"`
	ConsoleURL     string `json:"console_url"`
	Remediation    string `json:"remediation,omitempty"`
	Note           string `json:"note,omitempty"`
}

// checkNetwork probes the WeChat API and reports whether the caller IP is
// allowlisted.
//
// The probe runs in two steps. The first one carries no secret: it proves
// reachability and can name the address to allowlist when WeChat rejects the
// caller with 40164. The second one is credentialed and is the only evidence
// that can prove the allowlist PASSED.
func checkNetwork(cfg *config.Config) (doctorCheck, *networkDiagnostics) {
	diag := &networkDiagnostics{
		APIBase:        cfg.APIBase,
		ConsoleURL:     mpapi.ConsoleURL,
		WhitelistState: whitelistStateUnknown,
		WhitelistProbe: whitelistProbeAnonymous,
	}
	account, accountErr := config.ResolveAccount(cfg, "")
	if accountErr == nil {
		diag.Account = account.Alias
		diag.APIProxy = config.RedactProxy(config.ProxyFor(cfg, account))
	} else {
		diag.APIProxy = config.RedactProxy(cfg.APIProxy)
	}
	diag.APIProxyEnabled = diag.APIProxy != ""

	ctx, cancel := context.WithTimeout(apiCtx(), doctorNetworkFlags.networkTimeo)
	defer cancel()
	client, err := apiClientFor(cfg, account)
	if err != nil {
		diag.Remediation = "Check the API proxy configuration: " + err.Error()
		return doctorCheck{
			Name: "network", Status: "fail",
			Message: "the API proxy configuration is invalid",
			Fix:     diag.Remediation,
		}, diag
	}

	// The AppID whose allowlist the question is asked about. A request that
	// carries an AppID makes WeChat evaluate that account's allowlist; a
	// request without one cannot prove anything about it.
	requestedAppID := strings.TrimSpace(doctorNetworkFlags.appID)
	probeAppID := requestedAppID
	if probeAppID == "" && accountErr == nil {
		probeAppID = strings.TrimSpace(account.AppID)
	}
	diag.AppID = probeAppID
	if probeAppID != "" {
		diag.WhitelistProbe = whitelistProbeAppID
	}

	// Step 1: the AppID probe. It carries no secret, so it cannot mint a
	// token, but it does make WeChat judge the allowlist.
	probeErr := client.ProbeAllowlist(ctx, probeAppID)
	check := doctorCheck{Name: "network"}
	switch {
	case probeErr == nil:
		// WeChat answered a token request that carried no credential. That
		// is not a business verdict, so it proves nothing about the
		// allowlist.
		diag.Reachable = true
		diag.WhitelistState = whitelistStateUnknown
		diag.Note = "The WeChat API answered. The probe carried no credential, so the response says nothing about the IP allowlist."
		check.Status = "warn"
		check.Message = "the WeChat API is reachable, but the IP allowlist state is unverified"
	default:
		var apiErr *mpapi.APIError
		if !errors.As(probeErr, &apiErr) {
			// The request never reached WeChat: the path itself is broken.
			diag.WhitelistState = whitelistStateUnknown
			diag.Remediation = "Check the network path to " + cfg.APIBase + " and the API proxy configuration."
			check.Status = "fail"
			check.Message = "the WeChat API could not be reached: " + probeErr.Error()
			check.Fix = diag.Remediation
			break
		}
		// WeChat answered with a business error: the network path works.
		diag.Reachable = true
		diag.ErrCode = apiErr.ErrCode
		diag.ErrMsg = apiErr.ErrMsg
		switch {
		case apiErr.ErrCode == mpapi.ErrCodeIPNotInWhitelist:
			diag.WhitelistState = whitelistStateBlocked
			if ip, ok := mpapi.ObservedSourceIP(apiErr); ok {
				diag.ObservedSourceIP = ip
			}
			diag.Remediation = fmt.Sprintf(
				"Add %s to the Official Account IP allowlist under 我的业务与服务 -> 公众号 -> IP 白名单 at %s, then retry.",
				observedLabel(diag.ObservedSourceIP), mpapi.ConsoleURL)
			check.Status = "fail"
			check.Message = "WeChat rejected the caller IP (40164); the IP is not in the API allowlist"
			check.Fix = diag.Remediation
		case probeAppID == "":
			// The probe was anonymous, so WeChat evaluated no allowlist.
			diag.WhitelistState = whitelistStateUnknown
			diag.Note = fmt.Sprintf(
				"The WeChat API answered with a business error (errcode %d), but the probe carried no AppID, so WeChat evaluated no IP allowlist: the allowlist state is unverified. Run 'wechat-mp-cli auth login --dry-run' for a credentialed check.",
				apiErr.ErrCode)
			check.Status = "warn"
			check.Message = "the WeChat API is reachable, but the IP allowlist state is unverified"
		default:
			diag.WhitelistState = whitelistStateNotBlocked
			diag.Note = fmt.Sprintf(
				"WeChat answered with a business error (errcode %d) instead of an allowlist rejection, so the caller IP was not rejected by the IP allowlist. This probe sent no secret, so the credential was not validated.",
				apiErr.ErrCode)
			check.Status = "warn"
			check.Message = "the WeChat API is reachable and the caller IP was not rejected, but the credential was not validated"
		}
	}

	// Step 2: the credentialed probe. It is the only evidence that can prove
	// the allowlist PASSED, because only here do the AppID, the secret and
	// the caller IP meet at WeChat's allowlist check.
	//
	// It may only judge the AppID the verdict is about. An explicit --app-id
	// that is not the resolved account's app_id describes a DIFFERENT
	// account, and crediting that account's credential to it would report
	// an allowlist state nobody verified — through the default account's
	// egress path, no less. Such a probe is skipped instead.
	credentialedAppID := ""
	if accountErr == nil {
		credentialedAppID = strings.TrimSpace(account.AppID)
	}
	switch {
	case diag.WhitelistState == whitelistStateBlocked:
		// A 40164 is conclusive for the probed AppID; nothing more to ask.
	case credentialedAppID != "" && probeAppID != "" && credentialedAppID != probeAppID:
		diag.Note = strings.TrimSpace(diag.Note + fmt.Sprintf(
			" The credentialed probe was skipped: %s is not the resolved account's app_id (%s), so that account's credential could not prove anything about %s. Run 'wechat-mp-cli doctor --network' without --app-id to verify the account itself.",
			probeAppID, credentialedAppID, probeAppID))
	case credentialedAppID != "" && account.AppSecret != "":
		diag.WhitelistProbe = whitelistProbeCredentialed
		_, credErr := client.StableToken(ctx, account.AppID, account.AppSecret, false)
		switch {
		case credErr == nil:
			diag.WhitelistState = whitelistStateAllowed
			// The credentialed probe succeeded, so the error fields of the
			// earlier, credential-free stage no longer describe the result.
			// A passing diagnosis must not carry a stale errcode/errmsg:
			// a machine consumer that reads errcode would otherwise see an
			// error next to a verdict that says everything worked.
			diag.ErrCode = 0
			diag.ErrMsg = ""
			diag.Note = "A credentialed request succeeded, so WeChat accepted this AppID, secret and caller IP: the IP is in the API allowlist."
			check.Status = "pass"
			check.Message = "the WeChat API is reachable and the caller IP is allowlisted"
			check.Fix = ""
		default:
			var apiErr *mpapi.APIError
			if !errors.As(credErr, &apiErr) {
				diag.WhitelistState = whitelistStateUnknown
				diag.Note = "The credentialed probe failed before WeChat could judge the allowlist: " + credErr.Error()
				check.Status = "warn"
				check.Message = "the credentialed allowlist check could not be completed"
				break
			}
			diag.ErrCode = apiErr.ErrCode
			diag.ErrMsg = apiErr.ErrMsg
			if apiErr.ErrCode == mpapi.ErrCodeIPNotInWhitelist {
				diag.WhitelistState = whitelistStateBlocked
				if ip, ok := mpapi.ObservedSourceIP(apiErr); ok {
					diag.ObservedSourceIP = ip
				}
				diag.Remediation = fmt.Sprintf(
					"Add %s to the Official Account IP allowlist under 我的业务与服务 -> 公众号 -> IP 白名单 at %s, then retry.",
					observedLabel(diag.ObservedSourceIP), mpapi.ConsoleURL)
				check.Status = "fail"
				check.Message = "WeChat rejected the caller IP (40164); the IP is not in the API allowlist"
				check.Fix = diag.Remediation
				break
			}
			// WeChat rejected the credential, not the address: the request
			// passed the allowlist check.
			diag.WhitelistState = whitelistStateNotBlocked
			diag.Note = fmt.Sprintf(
				"The credentialed request reached WeChat's credential check, so the caller IP was not rejected by the IP allowlist, but the credential was refused (errcode %d).",
				apiErr.ErrCode)
			check.Status = "warn"
			check.Message = "the caller IP was not rejected by the API allowlist, but the credential was refused"
		}
	}

	// The optional generic public-address lookup runs on every path: it is
	// a separate question from the WeChat-observed address and must be
	// reported separately.
	if doctorNetworkFlags.publicIP {
		ip, source, err := lookupPublicIP(ctx)
		if err != nil {
			diag.Note = strings.TrimSpace(diag.Note + " The optional public-address lookup failed: " + err.Error())
		} else {
			diag.PublicIP = ip
			diag.PublicIPSource = source
		}
	}
	return check, diag
}

// observedLabel renders the observed address for a remediation sentence
// without pretending to know an address WeChat did not return.
func observedLabel(ip string) string {
	if ip == "" {
		return "the address WeChat observes for this machine (WeChat did not name it)"
	}
	return ip
}

// lookupPublicIP performs the OPTIONAL generic public-address lookup. It is
// deliberately separate from the WeChat-observed address: a public-IP service
// reports what the world sees, which is not necessarily what WeChat saw
// behind a proxy.
func lookupPublicIP(ctx context.Context) (string, string, error) {
	endpoint := strings.TrimSpace(doctorNetworkFlags.publicIPURL)
	if endpoint == "" {
		return "", "", errors.New("no public IP endpoint is configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "text/plain")
	client := &http.Client{Timeout: doctorNetworkFlags.networkTimeo}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", "", err
	}
	value := strings.TrimSpace(string(body))
	if net.ParseIP(value) == nil {
		return "", "", fmt.Errorf("the endpoint did not return an IP address")
	}
	return value, endpoint, nil
}

// initNetworkFlags registers the doctor network flags.
func initNetworkFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&doctorNetworkFlags.network, "network", false, "Probe the WeChat API and report whether the caller IP is allowlisted")
	cmd.Flags().StringVar(&doctorNetworkFlags.appID, "app-id", "", "AppID whose IP allowlist the probe judges (default: the resolved account's AppID)")
	cmd.Flags().BoolVar(&doctorNetworkFlags.publicIP, "public-ip", false, "Also look up the generic public address (never a substitute for the WeChat-observed address)")
	cmd.Flags().StringVar(&doctorNetworkFlags.publicIPURL, "public-ip-url", doctorNetworkFlags.publicIPURL, "Endpoint used by the optional public-address lookup")
	cmd.Flags().DurationVar(&doctorNetworkFlags.networkTimeo, "network-timeout", 10*time.Second, "Timeout for the network probe")
}
