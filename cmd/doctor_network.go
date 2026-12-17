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

var doctorNetworkFlags = struct {
	network      bool
	publicIP     bool
	publicIPURL  string
	networkTimeo time.Duration
}{
	publicIPURL:  "https://api.ipify.org",
	networkTimeo: 10 * time.Second,
}

// networkDiagnostics is the structured result of the network probe.
type networkDiagnostics struct {
	APIBase         string `json:"api_base"`
	APIProxy        string `json:"api_proxy"`
	APIProxyEnabled bool   `json:"api_proxy_enabled"`
	Account         string `json:"account,omitempty"`
	Reachable       bool   `json:"reachable"`
	WhitelistState  string `json:"whitelist_state"`
	ErrCode         int    `json:"errcode,omitempty"`
	ErrMsg          string `json:"errmsg,omitempty"`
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
func checkNetwork(cfg *config.Config) (doctorCheck, *networkDiagnostics) {
	diag := &networkDiagnostics{
		APIBase:        cfg.APIBase,
		ConsoleURL:     mpapi.ConsoleURL,
		WhitelistState: "unknown",
	}
	account, err := config.ResolveAccount(cfg, "")
	if err == nil {
		diag.Account = account.Alias
		diag.APIProxy = redactProxy(config.ProxyFor(cfg, account))
	} else {
		diag.APIProxy = redactProxy(cfg.APIProxy)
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
	probeErr := client.ProbeAllowlist(ctx)
	check := doctorCheck{}
	switch {
	case probeErr == nil:
		diag.Reachable = true
		diag.WhitelistState = "not_blocked"
		diag.Note = "The WeChat API answered. No 40164 was returned, so the caller IP was not rejected by the allowlist."
		check = doctorCheck{
			Name:    "network",
			Status:  "pass",
			Message: "the WeChat API is reachable and the caller IP was not rejected",
		}
	default:
		var apiErr *mpapi.APIError
		if errors.As(probeErr, &apiErr) {
			// WeChat answered with a business error: the network path works.
			diag.Reachable = true
			diag.ErrCode = apiErr.ErrCode
			diag.ErrMsg = apiErr.ErrMsg
			if apiErr.ErrCode == mpapi.ErrCodeIPNotInWhitelist {
				diag.WhitelistState = "blocked"
				if ip, ok := mpapi.ObservedSourceIP(apiErr); ok {
					diag.ObservedSourceIP = ip
				}
				diag.Remediation = fmt.Sprintf(
					"Add %s to the Official Account IP allowlist under 我的业务与服务 -> 公众号 -> IP 白名单 at %s, then retry.",
					observedLabel(diag.ObservedSourceIP), mpapi.ConsoleURL)
				check = doctorCheck{
					Name: "network", Status: "fail",
					Message: "WeChat rejected the caller IP (40164); the IP is not in the API allowlist",
					Fix:     diag.Remediation,
				}
				break
			}
			diag.WhitelistState = "not_blocked"
			diag.Note = "The WeChat API answered with a business error, not an allowlist rejection, so the caller IP was not blocked."
			check = doctorCheck{
				Name:    "network",
				Status:  "pass",
				Message: "the WeChat API is reachable and the caller IP was not rejected",
			}
		} else {
			diag.WhitelistState = "unknown"
			diag.Remediation = "Check the network path to " + cfg.APIBase + " and the API proxy configuration."
			check = doctorCheck{
				Name: "network", Status: "fail",
				Message: "the WeChat API could not be reached: " + probeErr.Error(),
				Fix:     diag.Remediation,
			}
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
	cmd.Flags().BoolVar(&doctorNetworkFlags.publicIP, "public-ip", false, "Also look up the generic public address (never a substitute for the WeChat-observed address)")
	cmd.Flags().StringVar(&doctorNetworkFlags.publicIPURL, "public-ip-url", doctorNetworkFlags.publicIPURL, "Endpoint used by the optional public-address lookup")
	cmd.Flags().DurationVar(&doctorNetworkFlags.networkTimeo, "network-timeout", 10*time.Second, "Timeout for the network probe")
}
