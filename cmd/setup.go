package cmd

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
	"github.com/spf13/cobra"
)

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Configure local WeChat Official Account access",
}

var accountCmd = &cobra.Command{
	Use:   "account",
	Short: "Manage configured Official Account credentials",
}

var accountAdd = struct {
	alias       string
	appID       string
	secret      string
	secretEnv   string
	proxy       string
	makeDefault bool
}{}

var accountAddCmd = writeCommand(&cobra.Command{
	Use:   "add",
	Short: "Add or update an account",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		secret := envOrFlagSecret(accountAdd.secret, accountAdd.secretEnv)
		payload := map[string]any{
			"alias":        accountAdd.alias,
			"app_id":       accountAdd.appID,
			"secret_set":   secret != "",
			"make_default": accountAdd.makeDefault,
		}
		// The preview is what the dry-run prints; the confirm token is bound
		// to the payload. A proxy URL may carry a password, so the preview
		// shows the redacted form while the binding keeps the exact value.
		preview := map[string]any{
			"alias":        accountAdd.alias,
			"app_id":       accountAdd.appID,
			"secret_set":   secret != "",
			"make_default": accountAdd.makeDefault,
		}
		if err := required(accountAdd.alias, "--alias"); err != nil {
			return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
		}
		if err := required(accountAdd.appID, "--app-id"); err != nil {
			return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
		}
		if err := required(secret, "--secret or --secret-env"); err != nil {
			return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
		}
		proxy := strings.TrimSpace(accountAdd.proxy)
		if proxy != "" {
			if err := validateProxyURL(proxy); err != nil {
				return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
			}
			payload["proxy"] = proxy
			preview["proxy"] = config.RedactProxy(proxy)
		}
		ok, err := confirmWrite("setup.account.add", payload, preview)
		if err != nil || !ok {
			return err
		}
		var saved *config.Config
		var validationErr error
		// The load/mutate/save cycle runs under the configuration lock so a
		// concurrent change cannot be overwritten.
		err = config.Update(func(cfg *config.Config) error {
			// An account keeps its own proxy override unless a new one is
			// given, so adding a credential never silently changes its
			// egress path.
			if !cmd.Flags().Changed("proxy") {
				if existing, ok := config.FindAccount(cfg, accountAdd.alias); ok {
					proxy = existing.Proxy
				}
			}
			if validationErr = config.AddOrUpdateAccount(cfg, config.Account{
				Alias:     accountAdd.alias,
				AppID:     accountAdd.appID,
				AppSecret: secret,
				Source:    "config",
				Proxy:     proxy,
			}, accountAdd.makeDefault); validationErr != nil {
				return validationErr
			}
			saved = cfg
			return nil
		})
		if validationErr != nil {
			return fail(ExitBadArgs, "E_VALIDATION", validationErr.Error(), false)
		}
		if err != nil {
			return handleError(err)
		}
		return printData(map[string]any{
			"saved":           true,
			"config_path":     config.FilePath(),
			"default_account": saved.DefaultAccount,
			"accounts":        config.PublicAccounts(saved),
		})
	},
}, "medium", "Writes encrypted app credentials into the local configuration file.")

var accountListCmd = readCommand(&cobra.Command{
	Use:   "list",
	Short: "List configured accounts without exposing secrets",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return handleError(err)
		}
		return printData(map[string]any{
			"default_account": cfg.DefaultAccount,
			"accounts":        config.PublicAccounts(cfg),
		})
	},
}, "account_list")

var accountDefaultAlias string

var accountDefaultCmd = writeCommand(&cobra.Command{
	Use:   "default",
	Short: "Set the default account",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		payload := map[string]any{"alias": accountDefaultAlias}
		if err := required(accountDefaultAlias, "--alias"); err != nil {
			return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
		}
		ok, err := confirmWrite("setup.account.default", payload, payload)
		if err != nil || !ok {
			return err
		}
		var saved *config.Config
		var notFound error
		err = config.Update(func(cfg *config.Config) error {
			if notFound = config.SetDefault(cfg, accountDefaultAlias); notFound != nil {
				return notFound
			}
			saved = cfg
			return nil
		})
		if notFound != nil {
			return fail(ExitNotFound, "E_NOT_FOUND", notFound.Error(), false)
		}
		if err != nil {
			return handleError(err)
		}
		return printData(map[string]any{"default_account": saved.DefaultAccount})
	},
}, "medium", "Changes which configured WeChat account subsequent commands use by default.")

var accountRemoveAlias string

var accountRemoveCmd = writeCommand(&cobra.Command{
	Use:   "remove",
	Short: "Remove an account from local configuration",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		payload := map[string]any{"alias": accountRemoveAlias}
		if err := required(accountRemoveAlias, "--alias"); err != nil {
			return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
		}
		ok, err := confirmWrite("setup.account.remove", payload, payload)
		if err != nil || !ok {
			return err
		}
		var saved *config.Config
		if err := config.Update(func(cfg *config.Config) error {
			if !config.RemoveAccount(cfg, accountRemoveAlias) {
				return errAccountNotFound
			}
			saved = cfg
			return nil
		}); err != nil {
			if errors.Is(err, errAccountNotFound) {
				return fail(ExitNotFound, "E_NOT_FOUND", "account not found", false)
			}
			return handleError(err)
		}
		return printData(map[string]any{
			"removed":         true,
			"default_account": saved.DefaultAccount,
			"accounts":        config.PublicAccounts(saved),
		})
	},
}, "medium", "Deletes local encrypted credentials for one configured account.")

var accountTestAlias string

var accountTestCmd = readCommand(&cobra.Command{
	Use:   "test",
	Short: "Fetch an access token to verify account credentials",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, account, err := resolveAccount(accountTestAlias)
		if err != nil {
			return fail(ExitBadArgs, "E_CONFIG", err.Error(), false)
		}
		client, err := apiClientFor(cfg, account)
		if err != nil {
			return handleError(err)
		}
		token, err := client.StableToken(apiCtx(), account.AppID, account.AppSecret, false)
		if err != nil {
			return handleError(err)
		}
		return printData(map[string]any{
			"account":    account.Alias,
			"app_id":     account.AppID,
			"api_base":   cfg.APIBase,
			"api_proxy":  config.RedactProxy(config.ProxyFor(cfg, account)),
			"token_ok":   strings.TrimSpace(token.AccessToken) != "",
			"expires_in": token.ExpiresIn,
		})
	},
}, "account_test")

var proxyCmd = &cobra.Command{
	Use:   "proxy",
	Short: "Manage optional API proxy configuration",
}

var proxySetURL string

var proxySetCmd = writeCommand(&cobra.Command{
	Use:   "set",
	Short: "Set API proxy URL for WeChat API requests",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := validateProxyURL(proxySetURL); err != nil {
			return fail(ExitBadArgs, "E_VALIDATION", err.Error(), false)
		}
		payload := map[string]any{"api_proxy": proxySetURL}
		// The preview shows the redacted URL: a proxy URL may carry a
		// password, and the dry-run preview is printed to stdout.
		preview := map[string]any{"api_proxy": config.RedactProxy(proxySetURL)}
		ok, err := confirmWrite("setup.proxy.set", payload, preview)
		if err != nil || !ok {
			return err
		}
		var saved *config.Config
		if err := config.Update(func(cfg *config.Config) error {
			cfg.APIProxy = strings.TrimSpace(proxySetURL)
			saved = cfg
			return nil
		}); err != nil {
			return handleError(err)
		}
		return printData(map[string]any{
			"saved":       true,
			"api_proxy":   config.RedactProxy(saved.APIProxy),
			"api_base":    saved.APIBase,
			"config_path": config.FilePath(),
		})
	},
}, "medium", "Changes the outbound network path used for WeChat API calls.")

var proxyClearCmd = writeCommand(&cobra.Command{
	Use:   "clear",
	Short: "Clear saved API proxy URL",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		payload := map[string]any{"api_proxy": ""}
		ok, err := confirmWrite("setup.proxy.clear", payload, payload)
		if err != nil || !ok {
			return err
		}
		if err := config.Update(func(cfg *config.Config) error {
			cfg.APIProxy = ""
			return nil
		}); err != nil {
			return handleError(err)
		}
		return printData(map[string]any{"saved": true, "api_proxy": ""})
	},
}, "medium", "Removes the saved API proxy and returns API calls to the direct network path.")

var proxyStatusCmd = readCommand(&cobra.Command{
	Use:   "status",
	Short: "Show effective API proxy configuration",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := loadConfig()
		if err != nil {
			return handleError(err)
		}
		overrides := []map[string]any{}
		for _, account := range cfg.Accounts {
			if account.Proxy == "" {
				continue
			}
			overrides = append(overrides, map[string]any{
				"alias": account.Alias,
				"proxy": config.RedactProxy(account.Proxy),
			})
		}
		return printData(map[string]any{
			"api_base":          cfg.APIBase,
			"api_proxy":         config.RedactProxy(cfg.APIProxy),
			"enabled":           strings.TrimSpace(cfg.APIProxy) != "",
			"account_overrides": overrides,
			"examples": []string{
				"ssh -N -D 127.0.0.1:1080 user@server.example.com",
				"WECHAT_MP_CLI_API_PROXY=socks5://127.0.0.1:1080 wechat-mp-cli setup account test",
			},
		})
	},
}, "proxy_status")

func init() {
	accountAddCmd.Flags().StringVar(&accountAdd.alias, "alias", "", "Local account alias")
	accountAddCmd.Flags().StringVar(&accountAdd.appID, "app-id", "", "WeChat Official Account AppID")
	accountAddCmd.Flags().StringVar(&accountAdd.secret, "secret", "", "WeChat Official Account AppSecret")
	accountAddCmd.Flags().StringVar(&accountAdd.secretEnv, "secret-env", "", "Environment variable that contains the AppSecret")
	accountAddCmd.Flags().StringVar(&accountAdd.proxy, "proxy", "", "Per-account API proxy override for this account")
	accountAddCmd.Flags().BoolVar(&accountAdd.makeDefault, "default", false, "Make this account the default")

	accountDefaultCmd.Flags().StringVar(&accountDefaultAlias, "alias", "", "Account alias to make default")
	accountRemoveCmd.Flags().StringVar(&accountRemoveAlias, "alias", "", "Account alias to remove")
	accountTestCmd.Flags().StringVar(&accountTestAlias, "account", "", "Account alias; defaults to configured default")

	proxySetCmd.Flags().StringVar(&proxySetURL, "url", "", "Proxy URL: http://, https://, socks5://, or socks5h://")
	proxyCmd.AddCommand(proxySetCmd, proxyClearCmd, proxyStatusCmd)

	accountCmd.AddCommand(accountAddCmd, accountListCmd, accountDefaultCmd, accountRemoveCmd, accountTestCmd)
	setupCmd.AddCommand(accountCmd, proxyCmd)
	rootCmd.AddCommand(setupCmd)
}

func validateProxyURL(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return required(value, "--url")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		// The parser's error quotes the URL, which may carry a password, so
		// only the reason is reported.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			return fmt.Errorf("the proxy URL is invalid: %w", urlErr.Err)
		}
		return fmt.Errorf("the proxy URL is invalid: %w", err)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return errors.New("proxy URL scheme must be http, https, socks5, or socks5h")
	}
	if parsed.Host == "" {
		return errors.New("proxy URL host is required")
	}
	return nil
}
