package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/confirm"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/output"
	"github.com/spf13/cobra"
)

// Guided WeChat Official Account sign-in.
//
// The WeChat console has no OAuth or device-code flow, so `auth login` gives
// the operator a `gh auth login`-shaped walkthrough: it points at the
// console, collects the AppID/AppSecret, verifies them with a FRESH token
// request over the same transport the business commands use, and — when
// WeChat rejects the caller IP (40164) — reports the address WeChat actually
// observed so it can be allowlisted, then retries.
//
// Everything here reuses the existing configuration and credential storage
// (internal/config, the OS keyring, the encrypted fallback); there is no
// second auth subsystem. `auth login` is a write command, so it follows the
// repo-wide dry-run -> confirm contract: --dry-run collects and VERIFIES the
// credential, --confirm persists it.

const (
	authLoginOperation  = "auth.login"
	authSwitchOperation = "auth.switch"
	authLogoutOperation = "auth.logout"
)

// errAccountNotFound marks a mutation that found no matching account, so the
// command layer can map it to E_NOT_FOUND instead of a generic error.
var errAccountNotFound = errors.New("account not found")

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Sign in to WeChat Official Accounts and manage the account roster",
}

var authLogin = struct {
	alias       string
	appID       string
	secret      string
	secretEnv   string
	makeDefault bool
	proxy       string
	timeout     time.Duration
	noBrowser   bool
	maxAttempts int
}{
	timeout:     30 * time.Second,
	maxAttempts: 3,
}

var authLoginCmd = writeCommand(&cobra.Command{
	Use:   "login",
	Short: "Guided sign-in that verifies an Official Account credential and saves it",
	Long: `Guided sign-in for a WeChat Official Account credential.

In a terminal it walks through the console, asks for the AppID and AppSecret
(AppSecret input is hidden), verifies them with a fresh token request, and on
WeChat error 40164 shows the source IP WeChat observed so it can be added to
the API IP allowlist before retrying.

Without a terminal it never prompts and never opens a browser: pass
--alias, --app-id and --secret-env (or --secret) instead.

The credential is only persisted by the confirm step:

  wechat-mp-cli auth login --dry-run
  wechat-mp-cli auth login --confirm <confirm_token>`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if dryRun {
			return authLoginDryRun(cmd)
		}
		return authLoginConfirm()
	},
}, "medium", "Stores verified WeChat Official Account credentials in the local configuration.")

var authListCmd = readCommand(&cobra.Command{
	Use:   "list",
	Short: "List configured accounts without exposing secrets",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return handleError(err)
		}
		accounts := config.PublicAccounts(cfg)
		return printData(map[string]any{
			"default_account": cfg.DefaultAccount,
			"count":           len(accounts),
			"accounts":        accounts,
		})
	},
}, "auth_list")

var authStatus = struct {
	account string
	all     bool
}{}

var authStatusCmd = readCommand(&cobra.Command{
	Use:   "status",
	Short: "Show the sign-in state of the configured accounts",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return handleError(err)
		}
		accounts := cfg.Accounts
		if !authStatus.all {
			alias := strings.TrimSpace(authStatus.account)
			if alias == "" {
				alias = cfg.DefaultAccount
			}
			if alias == "" {
				return printData(map[string]any{
					"default_account": cfg.DefaultAccount,
					"count":           0,
					"accounts":        []any{},
					"error":           "no account selected and no default account is configured",
				})
			}
			account, ok := config.FindAccount(cfg, alias)
			if !ok {
				return fail(ExitNotFound, output.ErrNotFound, fmt.Sprintf("account %q not configured", alias), false)
			}
			accounts = []config.Account{account}
		}
		states := make([]map[string]any, 0, len(accounts))
		for _, account := range accounts {
			states = append(states, accountAuthState(cfg, account))
		}
		return printData(map[string]any{
			"default_account": cfg.DefaultAccount,
			"count":           len(states),
			"accounts":        states,
		})
	},
}, "auth_status")

var authSwitchAlias string

var authSwitchCmd = writeCommand(&cobra.Command{
	Use:   "switch",
	Short: "Switch the default account used by commands without --account",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := required(authSwitchAlias, "--alias"); err != nil {
			return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
		}
		payload := map[string]any{"alias": authSwitchAlias}
		ok, err := confirmWrite(authSwitchOperation, payload, payload)
		if err != nil || !ok {
			return err
		}
		var saved *config.Config
		var notFound error
		previous := ""
		err = config.Update(func(cfg *config.Config) error {
			previous = cfg.DefaultAccount
			if notFound = config.SetDefault(cfg, authSwitchAlias); notFound != nil {
				return notFound
			}
			saved = cfg
			return nil
		})
		if notFound != nil {
			return fail(ExitNotFound, output.ErrNotFound, notFound.Error(), false)
		}
		if err != nil {
			return handleError(err)
		}
		return printData(map[string]any{
			"previous_default": previous,
			"default_account":  saved.DefaultAccount,
			"account":          authSwitchAlias,
		})
	},
}, "low", "Changes which configured WeChat account subsequent commands use by default.")

var authLogout = struct {
	alias string
	purge bool
}{}

var authLogoutCmd = writeCommand(&cobra.Command{
	Use:   "logout",
	Short: "Forget the stored credential of one account",
	Long: `Removes the stored credential of an account: the AppSecret is dropped
from the keyring and the configuration, and the cached access token for that
AppID is discarded. The alias and AppID stay in the roster, credential-less.

With --purge the account entry itself is removed as well.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := required(authLogout.alias, "--alias"); err != nil {
			return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
		}
		payload := map[string]any{"alias": authLogout.alias, "purge": authLogout.purge}
		ok, err := confirmWrite(authLogoutOperation, payload, payload)
		if err != nil || !ok {
			return err
		}
		var saved *config.Config
		var account config.Account
		if err := config.Update(func(cfg *config.Config) error {
			found, exists := config.FindAccount(cfg, authLogout.alias)
			if !exists {
				return errAccountNotFound
			}
			account = found
			if authLogout.purge {
				config.RemoveAccount(cfg, authLogout.alias)
			} else if _, ok := config.LogoutAccount(cfg, authLogout.alias); !ok {
				return errAccountNotFound
			}
			saved = cfg
			return nil
		}); err != nil {
			if errors.Is(err, errAccountNotFound) {
				return fail(ExitNotFound, output.ErrNotFound, fmt.Sprintf("account %q not configured", authLogout.alias), false)
			}
			return handleError(err)
		}
		return printData(map[string]any{
			"logged_out":      true,
			"purged":          authLogout.purge,
			"account":         account.Alias,
			"app_id":          account.AppID,
			"default_account": saved.DefaultAccount,
			"accounts":        config.PublicAccounts(saved),
		})
	},
}, "medium", "Deletes the locally stored credential of one configured account.")

func init() {
	authLoginCmd.Flags().StringVar(&authLogin.alias, "alias", "", "Local account alias for the credential")
	authLoginCmd.Flags().StringVar(&authLogin.appID, "app-id", "", "WeChat Official Account AppID")
	authLoginCmd.Flags().StringVar(&authLogin.secret, "secret", "", "WeChat Official Account AppSecret (prefer --secret-env)")
	authLoginCmd.Flags().StringVar(&authLogin.secretEnv, "secret-env", "", "Environment variable that contains the AppSecret")
	authLoginCmd.Flags().BoolVar(&authLogin.makeDefault, "default", false, "Make this account the default after signing in")
	authLoginCmd.Flags().StringVar(&authLogin.proxy, "proxy", "", "Per-account API proxy override for this account")
	authLoginCmd.Flags().DurationVar(&authLogin.timeout, "timeout", 30*time.Second, "Timeout for the credential verification request")
	authLoginCmd.Flags().BoolVar(&authLogin.noBrowser, "no-browser", false, "Never offer to open the WeChat console in a browser")
	authLoginCmd.Flags().IntVar(&authLogin.maxAttempts, "max-attempts", 3, "Maximum verification attempts when the caller IP is not allowlisted")

	authStatusCmd.Flags().StringVar(&authStatus.account, "account", "", "Account alias; defaults to the default account")
	authStatusCmd.Flags().BoolVar(&authStatus.all, "all", false, "Report every configured account")

	authSwitchCmd.Flags().StringVar(&authSwitchAlias, "alias", "", "Account alias to make the default")
	authLogoutCmd.Flags().StringVar(&authLogout.alias, "alias", "", "Account alias to sign out")
	authLogoutCmd.Flags().BoolVar(&authLogout.purge, "purge", false, "Also remove the account entry from the configuration")

	authCmd.AddCommand(authLoginCmd, authListCmd, authStatusCmd, authSwitchCmd, authLogoutCmd)
	rootCmd.AddCommand(authCmd)
}

// accountAuthState renders the sign-in state of one account: whether a
// credential is stored, where it is stored, whether a cached token is still
// valid, and which egress path its requests take. Secrets never appear —
// only the same short preview `setup account list` reports.
func accountAuthState(cfg *config.Config, account config.Account) map[string]any {
	effective := config.ProxyFor(cfg, account)
	state := map[string]any{
		"alias":   account.Alias,
		"app_id":  account.AppID,
		"default": account.Alias == cfg.DefaultAccount,
		"credentials": map[string]any{
			"configured":     account.AppSecret != "",
			"storage":        account.Storage,
			"secret_preview": config.PreviewSecret(account.AppSecret),
		},
		"api_base":          cfg.APIBase,
		"api_proxy":         config.RedactProxy(effective),
		"api_proxy_enabled": effective != "",
	}
	token := map[string]any{"cached": false, "valid": false}
	if cached, ok := config.LoadCachedToken(account.AppID); ok {
		token["cached"] = true
		token["valid"] = time.Until(cached.ExpiresAt) > 0
		token["expires_at"] = cached.ExpiresAt.UTC().Format(time.RFC3339)
	}
	state["token"] = token
	return state
}

// authLoginDryRun collects the credential, verifies it against WeChat with a
// fresh token request (never the cached one), and stages it for the confirm
// step.
func authLoginDryRun(cmd *cobra.Command) error {
	cfg, err := loadConfig()
	if err != nil {
		return handleError(err)
	}
	interactive, err := stdinIsTerminal()
	if err != nil {
		return handleError(err)
	}

	alias := strings.TrimSpace(authLogin.alias)
	appID := strings.TrimSpace(authLogin.appID)
	secret := envOrFlagSecret(authLogin.secret, authLogin.secretEnv)

	if interactive {
		// The walkthrough comes first: the operator has to know WHERE the
		// AppID and AppSecret come from before being asked for them.
		guideConsole(!authLogin.noBrowser)
	}

	if !interactive {
		// A non-interactive caller must supply everything up front: never
		// prompt, never open a browser.
		missing := []string{}
		if alias == "" {
			missing = append(missing, "--alias")
		}
		if appID == "" {
			missing = append(missing, "--app-id")
		}
		if secret == "" {
			missing = append(missing, "--secret-env")
		}
		if len(missing) > 0 {
			return fail(ExitBadArgs, output.ErrUsage,
				"auth login needs "+strings.Join(missing, ", ")+" when stdin is not a terminal",
				false)
		}
	} else {
		if alias == "" {
			alias, err = promptAlias(cfg)
			if err != nil {
				return err
			}
		}
		if appID == "" {
			appID, err = promptLine("AppID", "")
			if err != nil {
				return err
			}
		}
		if secret == "" {
			secret, err = promptSecret("AppSecret (input hidden)")
			if err != nil {
				return err
			}
		}
	}
	if err := required(alias, "--alias"); err != nil {
		return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
	}
	if err := required(appID, "--app-id"); err != nil {
		return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
	}
	if err := required(secret, "--secret or --secret-env"); err != nil {
		return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
	}

	// The proxy is per account: an override given here (or already stored
	// for this alias) wins over the global one, so two accounts can use
	// different egress paths.
	proxy := strings.TrimSpace(authLogin.proxy)
	if proxy == "" {
		if existing, ok := config.FindAccount(cfg, alias); ok {
			proxy = existing.Proxy
		}
	}
	if proxy != "" {
		if err := validateProxyURL(proxy); err != nil {
			return fail(ExitBadArgs, output.ErrValidation, err.Error(), false)
		}
	}
	// The verification must use exactly the egress path the account's
	// business calls use: its own override, or the global proxy.
	effectiveProxy := config.ProxyFor(cfg, config.Account{Alias: alias, Proxy: proxy})

	verified, err := verifyCredential(cmd, cfg, alias, appID, secret, effectiveProxy, interactive)
	if err != nil {
		return err
	}

	pending := &config.PendingLogin{
		Alias:       alias,
		AppID:       appID,
		AppSecret:   secret,
		Proxy:       proxy,
		MakeDefault: authLogin.makeDefault,
		AccessToken: verified.AccessToken,
		ExpiresIn:   verified.ExpiresIn,
	}
	// The token's lifetime is measured from the moment it was minted, not
	// from the moment the operator confirms the sign-in.
	if verified.AccessToken != "" && verified.ExpiresIn > 0 {
		pending.TokenExpiresAt = time.Now().Add(time.Duration(verified.ExpiresIn) * time.Second)
	}
	if err := config.SavePendingLogin(pending); err != nil {
		return fail(ExitError, output.ErrIO, err.Error(), false)
	}

	payload := pendingConfirmPayload(pending)
	token, expires, err := confirm.New(authLoginOperation, payload)
	if err != nil {
		return handleError(err)
	}
	preview := map[string]any{
		"alias":            alias,
		"app_id":           appID,
		"secret_set":       true,
		"secret_preview":   config.PreviewSecret(secret),
		"verified":         true,
		"make_default":     authLogin.makeDefault,
		"api_base":         cfg.APIBase,
		"api_proxy":        config.RedactProxy(effectiveProxy),
		"expires_in":       verified.ExpiresIn,
		"existing_account": existingAccountFlag(cfg, alias),
	}
	return printData(writePreview{
		Operation:    authLoginOperation,
		Preview:      preview,
		ConfirmToken: token,
		ExpiresAt:    expires.Format(time.RFC3339),
	})
}

// authLoginConfirm persists the credential that --dry-run verified. The
// staged record — not the command line — is the source of truth, so the
// secret never has to be typed or passed twice.
func authLoginConfirm() error {
	if forceMode {
		return fail(ExitConfirm, output.ErrConfirmationRequired, "--force is reserved; use --dry-run followed by --confirm", false)
	}
	if confirmFlag == "" {
		message := "auth login requires --dry-run first, then --confirm <confirm_token>"
		if interactive, _ := stdinIsTerminal(); !interactive {
			message += "; in a non-interactive session also pass --alias, --app-id and --secret-env"
		}
		return fail(ExitConfirm, output.ErrConfirmationRequired, message, false)
	}
	pending, err := config.LoadPendingLogin()
	if err != nil {
		if errors.Is(err, config.ErrNoPendingLogin) {
			return fail(ExitConflict, output.ErrConflict, "no pending sign-in to confirm; re-run --dry-run", false)
		}
		return handleError(err)
	}
	if err := confirm.Verify(confirmFlag, authLoginOperation, pendingConfirmPayload(pending)); err != nil {
		msg := "confirm token is invalid for this sign-in"
		if errors.Is(err, confirm.ErrExpired) {
			msg = "confirm token expired; run --dry-run again"
		}
		return fail(ExitConfirm, output.ErrConfirmationRequired, msg, false)
	}
	now := time.Now()
	if confirm.IsConsumed(confirmFlag, now) {
		return fail(ExitConflict, output.ErrConflict,
			"confirm token already used; the sign-in may have completed — re-run --dry-run to see current state", false)
	}
	confirm.MarkConsumed(confirmFlag, now)

	if alias := strings.TrimSpace(authLogin.alias); alias != "" && alias != pending.Alias {
		return fail(ExitConflict, output.ErrConflict,
			fmt.Sprintf("the staged sign-in is for account %q; re-run --dry-run to sign in as %q", pending.Alias, alias), false)
	}
	if appID := strings.TrimSpace(authLogin.appID); appID != "" && appID != pending.AppID {
		return fail(ExitConflict, output.ErrConflict,
			fmt.Sprintf("the staged sign-in is for AppID %q; re-run --dry-run to sign in as %q", pending.AppID, appID), false)
	}

	var saved *config.Config
	previousDefault := ""
	var validationErr error
	// The load/mutate/save cycle runs under the configuration lock so a
	// concurrent change cannot be overwritten.
	err = config.Update(func(cfg *config.Config) error {
		previousDefault = cfg.DefaultAccount
		proxy := pending.Proxy
		if proxy == "" {
			if existing, ok := config.FindAccount(cfg, pending.Alias); ok {
				proxy = existing.Proxy
			}
		}
		// An explicit --default promotes the account; otherwise the default
		// is left alone, so signing in never silently repoints other
		// commands.
		if validationErr = config.AddOrUpdateAccount(cfg, config.Account{
			Alias:     pending.Alias,
			AppID:     pending.AppID,
			AppSecret: pending.AppSecret,
			Source:    "config",
			Proxy:     proxy,
		}, pending.MakeDefault); validationErr != nil {
			return validationErr
		}
		saved = cfg
		return nil
	})
	if validationErr != nil {
		return fail(ExitBadArgs, output.ErrValidation, validationErr.Error(), false)
	}
	if err != nil {
		return handleError(err)
	}
	// The verification already minted a token; cache it so the next command
	// does not mint another one.
	persistVerifiedToken(pending)
	if err := config.DeletePendingLogin(); err != nil {
		output.Error("warning: pending sign-in not cleared: %v", err)
	}
	return printData(map[string]any{
		"signed_in":        true,
		"account":          pending.Alias,
		"app_id":           pending.AppID,
		"secret_set":       true,
		"secret_preview":   config.PreviewSecret(pending.AppSecret),
		"storage":          storageFor(saved, pending.Alias),
		"default_account":  saved.DefaultAccount,
		"previous_default": previousDefault,
		"made_default":     saved.DefaultAccount == pending.Alias && previousDefault != pending.Alias,
		"api_base":         saved.APIBase,
		"api_proxy":        config.RedactProxy(config.ProxyFor(saved, config.Account{Alias: pending.Alias, Proxy: savedProxyFor(saved, pending)})),
		"accounts":         config.PublicAccounts(saved),
	})
}

// savedProxyFor returns the proxy that is now stored for an alias.
func savedProxyFor(cfg *config.Config, pending *config.PendingLogin) string {
	if account, ok := config.FindAccount(cfg, pending.Alias); ok {
		return account.Proxy
	}
	return pending.Proxy
}

// persistVerifiedToken caches the token minted during the verification so the
// next command does not mint another one.
//
// The cached expiry is the ABSOLUTE deadline WeChat granted when the token
// was minted. Waiting between --dry-run and --confirm must never extend the
// token's life, so the lifetime is never recomputed from the confirmation
// time; a token that expired in the meantime is not cached at all.
func persistVerifiedToken(pending *config.PendingLogin) {
	if pending == nil || pending.AccessToken == "" || pending.TokenExpiresAt.IsZero() {
		return
	}
	if !pending.TokenExpiresAt.After(time.Now()) {
		output.Error("note: the verified token expired before the sign-in was confirmed; the next command will request a fresh one")
		return
	}
	if err := config.SaveCachedToken(pending.AppID, pending.AccessToken, pending.TokenExpiresAt); err != nil {
		output.Error("warning: token cache not persisted: %v", err)
	}
}

// pendingConfirmPayload binds the confirm token to the staged sign-in. The
// secret is deliberately NOT part of the payload: the staged record already
// carries it, and keeping it out means the token never depends on a secret
// travelling through the command line.
func pendingConfirmPayload(p *config.PendingLogin) map[string]any {
	return map[string]any{
		"pending_id":   p.ID,
		"alias":        p.Alias,
		"app_id":       p.AppID,
		"make_default": p.MakeDefault,
		"proxy":        p.Proxy,
	}
}

// verifyCredential performs a FRESH token request over the same transport and
// proxy the business commands use. It never reads the cached token.
//
// When WeChat rejects the caller IP (40164) the observed address is reported
// and, in a terminal, the operator is asked to allowlist it before a retry.
func verifyCredential(cmd *cobra.Command, cfg *config.Config, alias, appID, secret, proxy string, interactive bool) (*mpapi.AccessTokenResponse, error) {
	client, err := mpapi.NewWithProxy(cfg.APIBase, proxy)
	if err != nil {
		return nil, fail(ExitError, output.ErrNetwork, err.Error(), true)
	}
	attempts := authLogin.maxAttempts
	if attempts < 1 {
		attempts = 1
	}
	timeout := authLogin.timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	var observed string
	for attempt := 1; attempt <= attempts; attempt++ {
		ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
		token, err := client.StableToken(ctx, appID, secret, false)
		cancel()
		if err == nil {
			return token, nil
		}
		var apiErr *mpapi.APIError
		if !errors.As(err, &apiErr) || apiErr.ErrCode != mpapi.ErrCodeIPNotInWhitelist {
			return nil, handleError(err)
		}
		ip, hasIP := mpapi.ObservedSourceIP(apiErr)
		if !interactive {
			return nil, failWhitelist(apiErr, ip, hasIP, alias, appID, attempt)
		}
		if observed != "" && hasIP && ip != observed {
			output.Error("note: the observed source IP changed from %s to %s", observed, ip)
		}
		observed = ip
		reportWhitelist(ip, hasIP, attempt, attempts)
		if hasIP {
			offerClipboardCopy(ip)
		}
		if attempt == attempts {
			return nil, failWhitelist(apiErr, ip, hasIP, alias, appID, attempt)
		}
		if err := waitForAllowlist(); err != nil {
			return nil, err
		}
	}
	return nil, fail(ExitError, output.ErrAuth, "the credential could not be verified", false)
}

// offerClipboardCopy offers to put the observed address on the clipboard.
// Copying is opt-in and never fatal: a machine without a clipboard helper
// still gets the address printed above.
func offerClipboardCopy(ip string) {
	copy, err := confirmPrompt(fmt.Sprintf("Copy %s to the clipboard? [y/N]", ip))
	if err != nil || !copy {
		return
	}
	helper, err := copyToClipboardFunc(ip)
	if err != nil {
		output.Error("  Could not copy to the clipboard: %v", err)
		output.Error("  Copy it manually: %s", ip)
		return
	}
	output.Error("  Copied to the clipboard via %s.", helper)
}

// reportWhitelist prints the allowlist guidance to stderr. stdout stays
// reserved for the JSON envelope.
func reportWhitelist(ip string, hasIP bool, attempt, maxAttempts int) {
	output.Error("")
	if attempt > 1 {
		output.Error("  Attempt %d of %d:", attempt, maxAttempts)
	}
	if hasIP {
		output.Error("  WeChat rejected the call because this IP is not in the API allowlist:")
		output.Error("      %s", ip)
		output.Error("")
	} else {
		output.Error("  WeChat rejected the call because the caller IP is not in the API allowlist,")
		output.Error("  but the upstream message did not name the address. WeChat did not return an")
		output.Error("  observed source IP, so no address can be reported — check the allowlist in the console.")
		output.Error("")
	}
	output.Error("  Add the address under 我的业务与服务 -> 公众号 -> IP 白名单 at:")
	output.Error("      %s", mpapi.ConsoleURL)
	output.Error("")
}

// waitForAllowlist waits for the operator to confirm the allowlist update.
func waitForAllowlist() error {
	output.Error("Press Enter once the allowlist is updated (Ctrl-C to cancel)...")
	if _, err := readLine(); err != nil {
		return fail(ExitInterrupted, output.ErrInterrupted, "sign-in cancelled; no credentials were saved", true)
	}
	return nil
}

// failWhitelist renders the 40164 failure as a structured error envelope: the
// observed address WeChat reported (never a generic IP lookup), the console
// entry point, and the remediation.
func failWhitelist(apiErr *mpapi.APIError, ip string, hasIP bool, alias, appID string, attempt int) error {
	details := map[string]any{
		"errcode":         apiErr.ErrCode,
		"account":         alias,
		"app_id":          appID,
		"attempts":        attempt,
		"console_url":     mpapi.ConsoleURL,
		"whitelist_state": "blocked",
		"remediation":     "Add the observed IP to the Official Account IP allowlist in the WeChat console, then retry.",
		"hint":            "WeChat error 40164: the caller IP is not in the IP allowlist. The address below is the one WeChat observed for this request.",
	}
	if hasIP {
		details["observed_source_ip"] = ip
	} else {
		details["observed_source_ip"] = nil
		details["observed_source_ip_note"] = "WeChat did not return a source IP in this error, so the exact address to allowlist is unknown."
	}
	return failWithDetails(0, output.ErrForbidden, apiErr.Error(), details, false)
}

// storageFor reports where the secret of an alias ended up being stored.
func storageFor(cfg *config.Config, alias string) string {
	account, ok := config.FindAccount(cfg, alias)
	if !ok {
		return ""
	}
	return account.Storage
}

// existingAccountFlag reports whether the alias already had an entry.
func existingAccountFlag(cfg *config.Config, alias string) bool {
	_, ok := config.FindAccount(cfg, alias)
	return ok
}
