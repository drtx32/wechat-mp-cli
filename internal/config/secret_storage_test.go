package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSecretStorageModeIsReadFromTheEnvironment covers the switch that makes
// the storage backend visible across process boundaries: a child process
// inherits the variable, so a harness can pin the backend for the CLI it
// drives.
func TestSecretStorageModeIsReadFromTheEnvironment(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{"", storageAuto},
		{"auto", storageAuto},
		{"keyring", storageKeyring},
		{"encrypted-file", storageEncryptedFile},
		{"ENCRYPTED-FILE", storageEncryptedFile},
		{" encrypted-file ", storageEncryptedFile},
		{"nonsense", storageAuto},
	}
	for _, tc := range cases {
		t.Setenv(EnvSecretStorage, tc.value)
		if got := SecretStorageMode(); got != tc.want {
			t.Fatalf("SecretStorageMode() with %q = %q, want %q", tc.value, got, tc.want)
		}
	}
}

// TestEncryptedFileModeNeverTouchesTheKeyring is the regression for the
// macOS acceptance blocker: the keychain backend shells out to
// /usr/bin/security, which blocks forever when HOME has no login keychain.
// With the backend pinned to the encrypted file, the OS keyring is not
// written, not read and not deleted.
func TestEncryptedFileModeNeverTouchesTheKeyring(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	t.Setenv(EnvSecretStorage, storageEncryptedFile)

	calls := 0
	origSet, origGet, origDelete := keyringSet, keyringGet, keyringDelete
	keyringSet = func(string, string, string) error {
		calls++
		return nil
	}
	keyringGet = func(string, string) (string, error) {
		calls++
		return "", nil
	}
	keyringDelete = func(string, string) error {
		calls++
		return nil
	}
	defer func() {
		keyringSet, keyringGet, keyringDelete = origSet, origGet, origDelete
	}()

	cfg := &Config{Accounts: []Account{{Alias: "main", AppID: "wx-file", AppSecret: "file-secret"}}}
	if err := Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	if calls != 0 {
		t.Fatalf("the OS keyring was contacted %d time(s) in encrypted-file mode", calls)
	}

	raw, err := os.ReadFile(FilePath())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(raw), "file-secret") {
		t.Fatalf("config file must not contain the secret: %s", raw)
	}
	if !strings.Contains(string(raw), `"secret_storage": "encrypted-file"`) {
		t.Fatalf("config should declare the encrypted-file backend: %s", raw)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if calls != 0 {
		t.Fatalf("the OS keyring was contacted %d time(s) while loading", calls)
	}
	if len(loaded.Accounts) != 1 || loaded.Accounts[0].AppSecret != "file-secret" {
		t.Fatalf("loaded = %+v", loaded.Accounts)
	}
	if loaded.Accounts[0].Storage != storageEncryptedFile {
		t.Fatalf("Storage = %q, want %q", loaded.Accounts[0].Storage, storageEncryptedFile)
	}
}

// TestEncryptedFileModeRefusesAKeyringBackedAccount: a configuration whose
// secret lives in the OS keyring cannot be read while the keyring is
// forbidden. The error says so instead of failing with a bare keyring error.
func TestEncryptedFileModeRefusesAKeyringBackedAccount(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	cfg := &Config{Accounts: []Account{{Alias: "main", AppID: "wx-kr", AppSecret: "kr-secret"}}}
	if err := Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	// The account now lives in the keyring (the default mode).
	t.Setenv(EnvSecretStorage, storageEncryptedFile)
	if _, err := Load(); err == nil {
		t.Fatal("Load() should refuse to read a keyring-backed account in encrypted-file mode")
	} else if !strings.Contains(err.Error(), EnvSecretStorage) {
		t.Fatalf("the error should name the switch: %v", err)
	}
}

// TestKeyringModeRequiresTheKeyring: with the backend pinned to the keyring,
// a keyring refusal is an error instead of a silent fallback to the
// encrypted file.
func TestKeyringModeRequiresTheKeyring(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	t.Setenv(EnvSecretStorage, storageKeyring)

	origSet := keyringSet
	keyringSet = func(string, string, string) error { return os.ErrPermission }
	defer func() { keyringSet = origSet }()

	cfg := &Config{Accounts: []Account{{Alias: "main", AppID: "wx-require", AppSecret: "secret"}}}
	if err := Save(cfg); err == nil {
		t.Fatal("Save() should fail when the keyring refuses the secret")
	}
}

// TestSaveMigratesALegacyPlaintextProxy: a configuration written before the
// proxy password was encrypted keeps working, and the next save migrates it
// to the encrypted form.
func TestSaveMigratesALegacyPlaintextProxy(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	t.Setenv(EnvSecretStorage, storageEncryptedFile)

	legacy := `{
  "default_account": "main",
  "accounts": [
    {
      "alias": "main",
      "app_id": "wx-legacy",
      "app_secret_enc": "",
      "secret_storage": "encrypted-file",
      "proxy": "http://legacy:synthetic-legacy-password@127.0.0.1:9090"
    }
  ]
}`
	path := FilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(loaded.Accounts) != 1 {
		t.Fatalf("len(accounts) = %d, want 1", len(loaded.Accounts))
	}
	if loaded.Accounts[0].Proxy != "http://legacy:synthetic-legacy-password@127.0.0.1:9090" {
		t.Fatalf("Proxy = %q, want the legacy URL to keep working", loaded.Accounts[0].Proxy)
	}

	// Saving migrates the entry: the password leaves the clear-text field.
	if err := Save(loaded); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if strings.Contains(string(raw), "synthetic-legacy-password") {
		t.Fatalf("the migrated config still holds the proxy password: %s", raw)
	}
	if !strings.Contains(string(raw), "proxy_password_enc") {
		t.Fatalf("the migrated config has no encrypted proxy password: %s", raw)
	}
	roundTripped, err := Load()
	if err != nil {
		t.Fatalf("load after migration: %v", err)
	}
	if roundTripped.Accounts[0].Proxy != "http://legacy:synthetic-legacy-password@127.0.0.1:9090" {
		t.Fatalf("Proxy = %q, want the migrated URL to round-trip", roundTripped.Accounts[0].Proxy)
	}
}

// TestProxyPasswordIsEncryptedAtRest: SEC-SPEC §4 says the config file holds
// zero secrets. The proxy password is a credential, so it is stored
// encrypted while the rest of the URL stays readable.
func TestProxyPasswordIsEncryptedAtRest(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	t.Setenv(EnvSecretStorage, storageEncryptedFile)

	const password = "synthetic-proxy-password"
	cfg := &Config{
		APIProxy: "http://global:" + password + "@127.0.0.1:8080",
		Accounts: []Account{{
			Alias:     "main",
			AppID:     "wx-proxy",
			AppSecret: "secret",
			Proxy:     "http://own:" + password + "@127.0.0.1:9090",
		}},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(FilePath())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	body := string(raw)
	if strings.Contains(body, password) {
		t.Fatalf("the config file holds the proxy password in clear text: %s", body)
	}
	if !strings.Contains(body, "proxy_password_enc") {
		t.Fatalf("the config file has no encrypted proxy password: %s", body)
	}
	// The host and the port stay readable: only the password is a secret.
	if !strings.Contains(body, "127.0.0.1:9090") {
		t.Fatalf("the proxy host should stay readable: %s", body)
	}

	loaded, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.APIProxy != "http://global:"+password+"@127.0.0.1:8080" {
		t.Fatalf("APIProxy = %q, want the round-tripped URL", loaded.APIProxy)
	}
	if loaded.Accounts[0].Proxy != "http://own:"+password+"@127.0.0.1:9090" {
		t.Fatalf("Proxy = %q, want the round-tripped URL", loaded.Accounts[0].Proxy)
	}
}

// TestProxyWithoutAPasswordIsStoredAsIs: a proxy URL without credentials is
// not a secret, so it is stored as it is.
func TestProxyWithoutAPasswordIsStoredAsIs(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	t.Setenv(EnvSecretStorage, storageEncryptedFile)

	cfg := &Config{
		APIProxy: "socks5://127.0.0.1:1080",
		Accounts: []Account{{
			Alias:     "main",
			AppID:     "wx-proxy",
			AppSecret: "secret",
			Proxy:     "http://user@127.0.0.1:9090",
		}},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	raw, err := os.ReadFile(FilePath())
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(raw), `"api_proxy": "socks5://127.0.0.1:1080"`) {
		t.Fatalf("the global proxy should be stored verbatim: %s", raw)
	}
	if strings.Contains(string(raw), "proxy_password_enc") {
		t.Fatalf("a proxy without a password needs no encrypted password: %s", raw)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.APIProxy != "socks5://127.0.0.1:1080" {
		t.Fatalf("APIProxy = %q", loaded.APIProxy)
	}
	if loaded.Accounts[0].Proxy != "http://user@127.0.0.1:9090" {
		t.Fatalf("Proxy = %q", loaded.Accounts[0].Proxy)
	}
}

// TestPendingLoginKeepsTheProxyPasswordEncrypted: the staged sign-in holds a
// proxy URL too, and its password is a credential as well.
func TestPendingLoginKeepsTheProxyPasswordEncrypted(t *testing.T) {
	useTempHome(t)
	const password = "synthetic-pending-proxy-password"
	pending := &PendingLogin{
		Alias:       "prod",
		AppID:       "wx1",
		AppSecret:   "synthetic-secret",
		Proxy:       "http://alice:" + password + "@127.0.0.1:9090",
		AccessToken: "synthetic-access-token",
		ExpiresIn:   7200,
	}
	if err := SavePendingLogin(pending); err != nil {
		t.Fatalf("SavePendingLogin() error = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(FilePath()), "pending-login.json"))
	if err != nil {
		t.Fatalf("reading the pending record: %v", err)
	}
	if strings.Contains(string(raw), password) {
		t.Fatalf("the pending record stores the proxy password in clear text: %s", raw)
	}
	if !strings.Contains(string(raw), "proxy_password_enc") {
		t.Fatalf("the pending record has no encrypted proxy password: %s", raw)
	}
	loaded, err := LoadPendingLogin()
	if err != nil {
		t.Fatalf("LoadPendingLogin() error = %v", err)
	}
	if loaded.Proxy != pending.Proxy {
		t.Fatalf("Proxy = %q, want %q", loaded.Proxy, pending.Proxy)
	}
}

// TestEncryptedFileModeDoesNotBlockOnAnUnresponsiveKeyring simulates the
// macOS failure mode: the keychain backend shells out to /usr/bin/security,
// which blocks forever when the home directory has no login keychain. With
// the backend pinned to the encrypted file, the save completes without ever
// reaching the keyring.
func TestEncryptedFileModeDoesNotBlockOnAnUnresponsiveKeyring(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	t.Setenv(EnvSecretStorage, storageEncryptedFile)

	reached := make(chan struct{})
	origSet := keyringSet
	keyringSet = func(string, string, string) error {
		close(reached)
		select {} // block forever, like a keychain without a keychain
	}
	defer func() { keyringSet = origSet }()

	done := make(chan error, 1)
	go func() {
		done <- Save(&Config{Accounts: []Account{{Alias: "main", AppID: "wx-hang", AppSecret: "secret"}}})
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("save: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Save() blocked: the OS keyring was contacted in encrypted-file mode")
	}
	select {
	case <-reached:
		t.Fatal("the OS keyring was contacted in encrypted-file mode")
	default:
	}
}
