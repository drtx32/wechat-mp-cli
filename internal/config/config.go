package config

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const DefaultAPIBase = "https://api.weixin.qq.com"

type Config struct {
	DefaultAccount string    `json:"default_account,omitempty"`
	APIBase        string    `json:"api_base,omitempty"`
	APIProxy       string    `json:"api_proxy,omitempty"`
	Accounts       []Account `json:"accounts,omitempty"`
}

type Account struct {
	Alias     string `json:"alias"`
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret,omitempty"`
	Source    string `json:"source,omitempty"`
	// Proxy is an optional per-account proxy override. When set, this
	// account's API calls leave through it instead of the global APIProxy,
	// so two accounts can use different egress paths (and different
	// allowlisted source IPs) without colliding.
	Proxy string `json:"proxy,omitempty"`
	// Storage reports the at-rest backend that served the secret:
	// "keyring", "encrypted-file", or "" (env-provided).
	Storage string `json:"-"`
}

type diskConfig struct {
	DefaultAccount string `json:"default_account,omitempty"`
	APIBase        string `json:"api_base,omitempty"`
	APIProxy       string `json:"api_proxy,omitempty"`
	// APIProxyPasswordEnc holds the encrypted password of the global proxy
	// URL. The URL itself stays in clear text so the host and the port
	// remain readable; the password is a credential and must not sit on
	// disk.
	APIProxyPasswordEnc string        `json:"api_proxy_password_enc,omitempty"`
	Accounts            []diskAccount `json:"accounts,omitempty"`
}

type diskAccount struct {
	Alias         string `json:"alias"`
	AppID         string `json:"app_id"`
	AppSecret     string `json:"app_secret,omitempty"`
	AppSecretEnc  string `json:"app_secret_enc,omitempty"`
	SecretStorage string `json:"secret_storage,omitempty"`
	Proxy         string `json:"proxy,omitempty"`
	// ProxyPasswordEnc holds the encrypted password of the per-account
	// proxy URL.
	ProxyPasswordEnc string `json:"proxy_password_enc,omitempty"`
}

type PublicAccount struct {
	Alias            string `json:"alias"`
	AppID            string `json:"app_id"`
	Default          bool   `json:"default"`
	Source           string `json:"source"`
	HasAppSecret     bool   `json:"has_app_secret"`
	SecretStorage    string `json:"secret_storage,omitempty"`
	AppSecretPreview string `json:"app_secret_preview,omitempty"`
	// Proxy is the per-account proxy override, when one is configured.
	Proxy string `json:"proxy,omitempty"`
	// EffectiveProxy is the proxy this account's requests actually use: its
	// own override when set, otherwise the global one. It is reported so a
	// caller can tell which egress path an account takes.
	EffectiveProxy string `json:"effective_proxy,omitempty"`
}

func Dir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".wechat-mp-cli"
	}
	return filepath.Join(home, ".wechat-mp-cli")
}

func FilePath() string {
	return filepath.Join(Dir(), "config.json")
}

func Load() (*Config, error) {
	cfg := &Config{APIBase: DefaultAPIBase}
	data, err := os.ReadFile(FilePath())
	if err == nil {
		var disk diskConfig
		if err := json.Unmarshal(data, &disk); err != nil {
			return nil, fmt.Errorf("parsing config %s: %w", FilePath(), err)
		}
		cfg.DefaultAccount = strings.TrimSpace(disk.DefaultAccount)
		if strings.TrimSpace(disk.APIBase) != "" {
			cfg.APIBase = strings.TrimRight(strings.TrimSpace(disk.APIBase), "/")
		}
		cfg.APIProxy = strings.TrimSpace(disk.APIProxy)
		if disk.APIProxyPasswordEnc != "" {
			password, err := decrypt(disk.APIProxyPasswordEnc)
			if err != nil {
				return nil, fmt.Errorf("decrypting the api proxy password: %w", err)
			}
			cfg.APIProxy = joinProxyPassword(cfg.APIProxy, password)
		}
		for _, a := range disk.Accounts {
			secret := a.AppSecret
			storage := ""
			switch {
			case a.SecretStorage == storageKeyring:
				secret, err = readSecret(strings.TrimSpace(a.AppID))
				if err != nil {
					return nil, fmt.Errorf("reading app secret for %s from OS keyring (re-run 'wechat-mp-cli setup account add'): %w", a.Alias, err)
				}
				storage = storageKeyring
			case a.AppSecretEnc != "":
				secret, err = decrypt(a.AppSecretEnc)
				if err != nil {
					return nil, fmt.Errorf("decrypting app secret for %s: %w", a.Alias, err)
				}
				storage = storageEncryptedFile
			}
			proxy := strings.TrimSpace(a.Proxy)
			if a.ProxyPasswordEnc != "" {
				password, err := decrypt(a.ProxyPasswordEnc)
				if err != nil {
					return nil, fmt.Errorf("decrypting the proxy password for %s: %w", a.Alias, err)
				}
				proxy = joinProxyPassword(proxy, password)
			}
			cfg.Accounts = append(cfg.Accounts, Account{
				Alias:     strings.TrimSpace(a.Alias),
				AppID:     strings.TrimSpace(a.AppID),
				AppSecret: secret,
				Source:    "config",
				Proxy:     proxy,
				Storage:   storage,
			})
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("reading config: %w", err)
	}

	applyEnv(cfg)
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	return cfg, nil
}

// Save persists the configuration. The whole read-modify-write cycle a caller
// performs (load, mutate, save) must run through Update; Save on its own is
// for callers that already hold the configuration.
func Save(cfg *Config) error {
	return withFileLock(configLockFile, func() error {
		return saveLocked(cfg)
	})
}

// Update loads the configuration, applies mutate to it and persists the
// result — all while holding the configuration lock. Two processes that both
// change the configuration therefore serialize instead of overwriting each
// other's change.
//
// The mutator may clear cached tokens (which takes the token-cache lock);
// the lock order is always configuration -> token cache, so no deadlock can
// form.
func Update(mutate func(cfg *Config) error) error {
	return withFileLock(configLockFile, func() error {
		cfg, err := Load()
		if err != nil {
			return err
		}
		if err := mutate(cfg); err != nil {
			return err
		}
		return saveLocked(cfg)
	})
}

// saveLocked writes the configuration. The caller must hold the
// configuration lock.
func saveLocked(cfg *Config) error {
	proxyClear, proxyPassword, _ := splitProxyPassword(cfg.APIProxy)
	disk := diskConfig{
		DefaultAccount: strings.TrimSpace(cfg.DefaultAccount),
		APIBase:        strings.TrimRight(strings.TrimSpace(cfg.APIBase), "/"),
		APIProxy:       proxyClear,
	}
	if disk.APIBase == "" {
		disk.APIBase = DefaultAPIBase
	}
	if proxyPassword != "" {
		enc, err := encrypt(proxyPassword)
		if err != nil {
			return fmt.Errorf("encrypting the api proxy password: %w", err)
		}
		disk.APIProxyPasswordEnc = enc
	}
	for i := range cfg.Accounts {
		a := &cfg.Accounts[i]
		appID := strings.TrimSpace(a.AppID)
		accountProxy, accountProxyPassword, _ := splitProxyPassword(a.Proxy)
		entry := diskAccount{
			Alias: strings.TrimSpace(a.Alias),
			AppID: appID,
			Proxy: accountProxy,
		}
		if accountProxyPassword != "" {
			enc, err := encrypt(accountProxyPassword)
			if err != nil {
				return fmt.Errorf("encrypting the proxy password for %s: %w", a.Alias, err)
			}
			entry.ProxyPasswordEnc = enc
		}
		// A logged-out account keeps its alias and app_id but holds no
		// secret: drop any stored secret instead of writing an empty one.
		if strings.TrimSpace(a.AppSecret) == "" {
			// The stored secret is keyed by app_id, so every alias of the
			// same Official Account shares ONE entry: drop it only when no
			// other alias of that app_id still depends on it.
			if !secretHeldByOtherAlias(cfg, a.Alias, appID) {
				deleteSecret(appID)
			}
			a.Storage = ""
			disk.Accounts = append(disk.Accounts, entry)
			continue
		}
		// Keyring three-part pattern (SEC-SPEC §4): secret to the OS keyring,
		// zero-secret config. Machine-bound file encryption only as the
		// visible fallback when no keyring service is available.
		storage, err := storeSecret(appID, a.AppSecret)
		if err != nil {
			return err
		}
		if storage == storageKeyring {
			a.Storage = storageKeyring
			entry.SecretStorage = storageKeyring
			disk.Accounts = append(disk.Accounts, entry)
			continue
		}
		secretEnc, err := encrypt(a.AppSecret)
		if err != nil {
			return fmt.Errorf("encrypting app secret for %s: %w", a.Alias, err)
		}
		a.Storage = storageEncryptedFile
		entry.SecretStorage = storageEncryptedFile
		entry.AppSecretEnc = secretEnc
		disk.Accounts = append(disk.Accounts, entry)
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding config: %w", err)
	}
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	if err := writeFileAtomic(FilePath(), data, 0o600); err != nil {
		return fmt.Errorf("writing config: %w", err)
	}
	return nil
}

func AddOrUpdateAccount(cfg *Config, account Account, makeDefault bool) error {
	account.Alias = strings.TrimSpace(account.Alias)
	account.AppID = strings.TrimSpace(account.AppID)
	account.AppSecret = strings.TrimSpace(account.AppSecret)
	account.Proxy = strings.TrimSpace(account.Proxy)
	if account.Alias == "" {
		return errors.New("account alias is required")
	}
	if account.AppID == "" {
		return errors.New("app_id is required")
	}
	if account.AppSecret == "" {
		return errors.New("app_secret is required")
	}
	for i, existing := range cfg.Accounts {
		if existing.Alias == account.Alias {
			cfg.Accounts[i] = account
			if makeDefault || cfg.DefaultAccount == "" {
				cfg.DefaultAccount = account.Alias
			}
			return nil
		}
	}
	cfg.Accounts = append(cfg.Accounts, account)
	if makeDefault || cfg.DefaultAccount == "" {
		cfg.DefaultAccount = account.Alias
	}
	return nil
}

// ProxyFor returns the proxy an account's API requests must use: the
// account's own override when it has one, otherwise the global proxy. Keeping
// the override per account is what isolates two accounts that need different
// egress paths (and therefore different allowlisted source IPs).
func ProxyFor(cfg *Config, account Account) string {
	if account.Proxy != "" {
		return account.Proxy
	}
	if cfg == nil {
		return ""
	}
	return cfg.APIProxy
}

// LogoutAccount clears the stored credential of one account: the secret is
// dropped from the keyring and from the config entry, and the cached access
// token for that app_id is discarded. The alias and app_id stay in the
// configuration so the account remains visible in the roster, credential-less.
// It reports whether an account with that alias existed.
//
// The stored secret is keyed by app_id, so every alias of the same Official
// Account shares ONE entry: signing one alias out leaves the shared entry in
// place as long as another alias of that app_id still holds a credential.
func LogoutAccount(cfg *Config, alias string) (Account, bool) {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return Account{}, false
	}
	for i, a := range cfg.Accounts {
		if a.Alias != alias {
			continue
		}
		appID := strings.TrimSpace(a.AppID)
		// The alias gives up its credential first; the shared entry then
		// only goes away when no other alias of that app_id needs it.
		cfg.Accounts[i].AppSecret = ""
		cfg.Accounts[i].Storage = ""
		if !secretHeldByOtherAlias(cfg, alias, appID) {
			deleteSecret(appID)
		}
		_ = ClearCachedToken(appID)
		return cfg.Accounts[i], true
	}
	return Account{}, false
}

// secretHeldByOtherAlias reports whether another alias of the same app_id
// still depends on the stored secret.
//
// The stored secret is keyed by app_id — the OS keyring entry and the
// encrypted file slot both are — so every alias of the same Official Account
// shares ONE stored secret. Dropping it because ONE alias was signed out
// would take the other alias's credential with it.
//
// The alias that is given up is skipped: it no longer holds anything.
func secretHeldByOtherAlias(cfg *Config, alias, appID string) bool {
	appID = strings.TrimSpace(appID)
	alias = strings.TrimSpace(alias)
	if appID == "" {
		return false
	}
	for _, a := range cfg.Accounts {
		if strings.TrimSpace(a.Alias) == alias {
			continue
		}
		if strings.TrimSpace(a.AppID) != appID {
			continue
		}
		// The alias holds a credential, or the configuration says its
		// secret lives in the OS keyring under this app_id.
		if strings.TrimSpace(a.AppSecret) != "" || strings.TrimSpace(a.Storage) == storageKeyring {
			return true
		}
	}
	return false
}

func RemoveAccount(cfg *Config, alias string) bool {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return false
	}
	removedAppID := ""
	removed := false
	for _, a := range cfg.Accounts {
		if a.Alias == alias {
			removedAppID = strings.TrimSpace(a.AppID)
			removed = true
			break
		}
	}
	if !removed {
		return false
	}
	// The scan runs before the roster is rebuilt, so it still sees every
	// alias: the shared secret survives while another alias of the same
	// app_id holds a credential.
	keepSecret := secretHeldByOtherAlias(cfg, alias, removedAppID)
	remaining := make([]Account, 0, len(cfg.Accounts))
	for _, a := range cfg.Accounts {
		if a.Alias == alias {
			continue
		}
		remaining = append(remaining, a)
	}
	cfg.Accounts = remaining
	if !keepSecret {
		// Best-effort cleanup of the keyring secret and cached token.
		deleteSecret(removedAppID)
	}
	_ = ClearCachedToken(removedAppID)
	if cfg.DefaultAccount == alias {
		cfg.DefaultAccount = ""
		if len(cfg.Accounts) > 0 {
			cfg.DefaultAccount = cfg.Accounts[0].Alias
		}
	}
	return removed
}

func SetDefault(cfg *Config, alias string) error {
	if _, ok := FindAccount(cfg, alias); !ok {
		return fmt.Errorf("account %q not found", alias)
	}
	cfg.DefaultAccount = alias
	return nil
}

func ResolveAccount(cfg *Config, alias string) (Account, error) {
	if strings.TrimSpace(alias) == "" {
		alias = cfg.DefaultAccount
	}
	if strings.TrimSpace(alias) == "" && len(cfg.Accounts) == 1 {
		return cfg.Accounts[0], nil
	}
	account, ok := FindAccount(cfg, alias)
	if !ok {
		return Account{}, fmt.Errorf("account %q not configured", alias)
	}
	if account.AppID == "" || account.AppSecret == "" {
		return Account{}, fmt.Errorf("account %q is missing app_id or app_secret", alias)
	}
	return account, nil
}

func FindAccount(cfg *Config, alias string) (Account, bool) {
	alias = strings.TrimSpace(alias)
	for _, a := range cfg.Accounts {
		if a.Alias == alias {
			return a, true
		}
	}
	return Account{}, false
}

func PublicAccounts(cfg *Config) []PublicAccount {
	out := make([]PublicAccount, 0, len(cfg.Accounts))
	for _, a := range cfg.Accounts {
		out = append(out, PublicAccount{
			Alias:            a.Alias,
			AppID:            a.AppID,
			Default:          a.Alias == cfg.DefaultAccount,
			Source:           a.Source,
			HasAppSecret:     a.AppSecret != "",
			SecretStorage:    a.Storage,
			AppSecretPreview: previewSecret(a.AppSecret),
			// The proxy URLs are redacted: a proxy URL may carry a password,
			// and a public record is printed to stdout.
			Proxy:          RedactProxy(a.Proxy),
			EffectiveProxy: RedactProxy(ProxyFor(cfg, a)),
		})
	}
	return out
}

// RedactProxy removes the password from a proxy URL so a URL that carries
// credentials never reaches stdout, stderr, an error envelope or the audit
// log. A URL without credentials is returned unchanged.
func RedactProxy(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User == nil {
		// A URL the parser rejects is still a URL that may carry a
		// password, so the userinfo is redacted textually.
		return redactUserInfo(value)
	}
	if _, hasPassword := parsed.User.Password(); !hasPassword {
		return value
	}
	// "redacted" has no characters a URL encoder would escape, so the marker
	// stays readable in the output.
	parsed.User = url.UserPassword(parsed.User.Username(), "redacted")
	return parsed.String()
}

// redactUserInfo removes the password from the userinfo of a URL that
// url.Parse could not handle. It only touches the authority section, so the
// rest of the URL is preserved byte for byte.
func redactUserInfo(value string) string {
	schemeEnd := strings.Index(value, "//")
	if schemeEnd < 0 {
		return value
	}
	authorityStart := schemeEnd + 2
	authorityEnd := len(value)
	if idx := strings.IndexAny(value[authorityStart:], "/?#"); idx >= 0 {
		authorityEnd = authorityStart + idx
	}
	authority := value[authorityStart:authorityEnd]
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return value
	}
	userinfo := authority[:at]
	colon := strings.Index(userinfo, ":")
	if colon < 0 {
		return value
	}
	return value[:authorityStart] + userinfo[:colon] + ":redacted" + authority[at:] + value[authorityEnd:]
}

func applyEnv(cfg *Config) {
	if base := strings.TrimSpace(os.Getenv("WECHAT_MP_CLI_API_BASE")); base != "" {
		cfg.APIBase = strings.TrimRight(base, "/")
	}
	if proxy := strings.TrimSpace(os.Getenv("WECHAT_MP_CLI_API_PROXY")); proxy != "" {
		cfg.APIProxy = proxy
	}
	appID := firstEnv("WECHAT_MP_CLI_APP_ID", "WECHAT_APP_ID", "WECHAT_APPID")
	appSecret := firstEnv("WECHAT_MP_CLI_APP_SECRET", "WECHAT_APP_SECRET", "WECHAT_APPSECRET")
	if appID == "" && appSecret == "" {
		return
	}
	alias := firstEnv("WECHAT_MP_CLI_ACCOUNT", "WECHAT_ACCOUNT")
	if alias == "" {
		alias = "env"
	}
	account := Account{
		Alias:     alias,
		AppID:     appID,
		AppSecret: appSecret,
		Source:    "env",
	}
	replaced := false
	for i, existing := range cfg.Accounts {
		if existing.Alias == alias {
			cfg.Accounts[i] = account
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.Accounts = append(cfg.Accounts, account)
	}
	if cfg.DefaultAccount == "" || firstEnv("WECHAT_MP_CLI_ACCOUNT", "WECHAT_ACCOUNT") != "" {
		cfg.DefaultAccount = alias
	}
}

func firstEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func previewSecret(secret string) string {
	if secret == "" {
		return ""
	}
	if len(secret) <= 8 {
		return "***"
	}
	return secret[:4] + "..." + secret[len(secret)-4:]
}

// PreviewSecret returns the short, non-reversible preview of a secret that
// every public surface reports instead of the value itself.
func PreviewSecret(secret string) string {
	return previewSecret(secret)
}

func machineKey() ([]byte, error) {
	home, _ := os.UserHomeDir()
	host, _ := os.Hostname()
	sum := sha256.Sum256([]byte("wechat-mp-cli-config-v1|" + host + "|" + home))
	return sum[:], nil
}

func encrypt(value string) (string, error) {
	key, err := machineKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(value), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decrypt(encoded string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	key, err := machineKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", errors.New("encrypted value is too short")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
