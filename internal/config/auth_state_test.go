package config

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

// useTempHome points the configuration directory at a scratch HOME so the
// tests never touch the developer's real credentials.
func useTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	keyring.MockInit()
	return home
}

func TestSaveAndLoadRoundTripKeepsPerAccountProxy(t *testing.T) {
	useTempHome(t)
	cfg := &Config{
		DefaultAccount: "prod",
		APIBase:        DefaultAPIBase,
		APIProxy:       "socks5://127.0.0.1:1080",
		Accounts: []Account{
			{Alias: "prod", AppID: "wx1", AppSecret: "secret-one", Source: "config"},
			{Alias: "stage", AppID: "wx2", AppSecret: "secret-two", Source: "config", Proxy: "http://127.0.0.1:7890"},
		},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(loaded.Accounts) != 2 {
		t.Fatalf("len(accounts) = %d, want 2", len(loaded.Accounts))
	}
	if loaded.Accounts[1].Proxy != "http://127.0.0.1:7890" {
		t.Fatalf("per-account proxy = %q", loaded.Accounts[1].Proxy)
	}
	if loaded.Accounts[0].Proxy != "" {
		t.Fatalf("unexpected proxy on the first account: %q", loaded.Accounts[0].Proxy)
	}
}

func TestProxyForPrefersTheAccountOverride(t *testing.T) {
	cfg := &Config{APIProxy: "socks5://global:1080"}
	withOverride := Account{Alias: "a", Proxy: "http://own:7890"}
	without := Account{Alias: "b"}

	if got := ProxyFor(cfg, withOverride); got != "http://own:7890" {
		t.Fatalf("ProxyFor(override) = %q", got)
	}
	if got := ProxyFor(cfg, without); got != "socks5://global:1080" {
		t.Fatalf("ProxyFor(without override) = %q", got)
	}
}

func TestLogoutAccountClearsTheSecretAndTheCachedToken(t *testing.T) {
	useTempHome(t)
	cfg := &Config{
		DefaultAccount: "prod",
		Accounts:       []Account{{Alias: "prod", AppID: "wx1", AppSecret: "secret-one", Source: "config"}},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if err := SaveCachedToken("wx1", "token-value", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("SaveCachedToken() error = %v", err)
	}
	if _, ok := LoadCachedToken("wx1"); !ok {
		t.Fatal("the token should be cached before the logout")
	}

	loggedOut, ok := LogoutAccount(cfg, "prod")
	if !ok {
		t.Fatal("LogoutAccount() reported the account was missing")
	}
	if loggedOut.AppSecret != "" {
		t.Fatalf("the secret survived the logout: %q", loggedOut.AppSecret)
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	reloaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if reloaded.Accounts[0].AppSecret != "" {
		t.Fatalf("the secret came back: %q", reloaded.Accounts[0].AppSecret)
	}
	if _, ok := LoadCachedToken("wx1"); ok {
		t.Fatal("the cached token survived the logout")
	}
	// The alias stays in the roster so the account remains visible.
	if reloaded.Accounts[0].Alias != "prod" || reloaded.Accounts[0].AppID != "wx1" {
		t.Fatalf("the account entry was not preserved: %#v", reloaded.Accounts[0])
	}
}

// TestSaveDoesNotWriteAnEmptySecret asserts a logged-out account never stores
// an empty secret in the keyring (which would shadow the real one).
func TestSaveDoesNotWriteAnEmptySecret(t *testing.T) {
	useTempHome(t)
	cfg := &Config{Accounts: []Account{{Alias: "prod", AppID: "wx1", AppSecret: "secret-one", Source: "config"}}}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	cfg.Accounts[0].AppSecret = ""
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, err := keyring.Get(keyringService, keyringAccountKey("wx1")); err == nil {
		t.Fatal("the keyring still holds the old secret after the logout")
	}
}

// TestConcurrentSavesKeepEveryAccount asserts the read-modify-write cycle of
// two processes cannot drop an account: Update holds the configuration lock
// across the load, the mutation and the write.
func TestConcurrentSavesKeepEveryAccount(t *testing.T) {
	useTempHome(t)
	base := &Config{DefaultAccount: "a", Accounts: []Account{{Alias: "a", AppID: "wx1", AppSecret: "s1", Source: "config"}}}
	if err := Save(base); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			alias := string(rune('b' + i))
			err := Update(func(cfg *Config) error {
				return AddOrUpdateAccount(cfg, Account{Alias: alias, AppID: "wx-" + alias, AppSecret: "secret", Source: "config"}, false)
			})
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent save error = %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(loaded.Accounts) != 5 {
		names := make([]string, 0, len(loaded.Accounts))
		for _, a := range loaded.Accounts {
			names = append(names, a.Alias)
		}
		t.Fatalf("accounts after concurrent saves = %v, want 5", names)
	}
}

// TestPendingLoginRoundTrip covers the staged credential the confirm step
// applies: it must survive a process boundary, stay encrypted on disk, and
// disappear once consumed.
func TestPendingLoginRoundTrip(t *testing.T) {
	home := useTempHome(t)
	pending := &PendingLogin{
		Alias:       "prod",
		AppID:       "wx1",
		AppSecret:   "super-secret-value",
		Proxy:       "http://127.0.0.1:7890",
		MakeDefault: true,
		AccessToken: "token-value",
		ExpiresIn:   7200,
	}
	if err := SavePendingLogin(pending); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	if pending.ID == "" {
		t.Fatal("SavePendingLogin() did not assign an id")
	}

	raw, err := os.ReadFile(filepath.Join(home, ".wechat-mp-cli", "pending-login.json"))
	if err != nil {
		t.Fatalf("reading the pending record: %v", err)
	}
	if strings.Contains(string(raw), "super-secret-value") {
		t.Fatal("the pending record stores the secret in clear text")
	}

	loaded, err := LoadPendingLogin()
	if err != nil {
		t.Fatalf("LoadPendingLogin() error = %v", err)
	}
	if loaded.AppSecret != "super-secret-value" {
		t.Fatalf("AppSecret = %q", loaded.AppSecret)
	}
	if loaded.Alias != "prod" || loaded.AppID != "wx1" || !loaded.MakeDefault {
		t.Fatalf("loaded = %#v", loaded)
	}
	if loaded.ID != pending.ID {
		t.Fatalf("id = %q, want %q", loaded.ID, pending.ID)
	}

	if err := DeletePendingLogin(); err != nil {
		t.Fatalf("DeletePendingLogin() error = %v", err)
	}
	if _, err := LoadPendingLogin(); err == nil {
		t.Fatal("the pending record survived the delete")
	}
}

func TestLoadPendingLoginReportsNothingStaged(t *testing.T) {
	useTempHome(t)
	if _, err := LoadPendingLogin(); err != ErrNoPendingLogin {
		t.Fatalf("LoadPendingLogin() error = %v, want ErrNoPendingLogin", err)
	}
}

func TestLoadPendingLoginDropsAnExpiredRecord(t *testing.T) {
	useTempHome(t)
	pending := &PendingLogin{
		Alias:     "prod",
		AppID:     "wx1",
		AppSecret: "secret",
		ExpiresAt: time.Now().Add(-time.Minute),
	}
	if err := SavePendingLogin(pending); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	if _, err := LoadPendingLogin(); err != ErrNoPendingLogin {
		t.Fatalf("LoadPendingLogin() error = %v, want ErrNoPendingLogin", err)
	}
}

// TestSavePendingLoginReplacesThePreviousOne keeps a single sign-in in
// flight: a second --dry-run invalidates the first confirm token.
func TestSavePendingLoginReplacesThePreviousOne(t *testing.T) {
	useTempHome(t)
	first := &PendingLogin{Alias: "a", AppID: "wx1", AppSecret: "s1"}
	if err := SavePendingLogin(first); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	second := &PendingLogin{Alias: "b", AppID: "wx2", AppSecret: "s2"}
	if err := SavePendingLogin(second); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	loaded, err := LoadPendingLogin()
	if err != nil {
		t.Fatalf("LoadPendingLogin() error = %v", err)
	}
	if loaded.Alias != "b" {
		t.Fatalf("alias = %q, want b", loaded.Alias)
	}
}
