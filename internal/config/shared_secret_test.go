package config

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

// fakeKeyring replaces the OS keyring seams with an in-memory store, keyed
// the way the real keyring is: by app_id, so two aliases of the same Official
// Account share ONE entry.
type fakeKeyring struct {
	mu      sync.Mutex
	entries map[string]string
	deleted []string
}

// useFakeKeyring installs the in-memory keyring and returns it.
func useFakeKeyring(t *testing.T) *fakeKeyring {
	t.Helper()
	store := &fakeKeyring{entries: map[string]string{}}
	origSet, origGet, origDelete := keyringSet, keyringGet, keyringDelete
	keyringSet = func(service, key, secret string) error {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.entries[key] = secret
		return nil
	}
	keyringGet = func(service, key string) (string, error) {
		store.mu.Lock()
		defer store.mu.Unlock()
		secret, ok := store.entries[key]
		if !ok {
			return "", fmt.Errorf("secret not found in keyring")
		}
		return secret, nil
	}
	keyringDelete = func(service, key string) error {
		store.mu.Lock()
		defer store.mu.Unlock()
		store.deleted = append(store.deleted, key)
		delete(store.entries, key)
		return nil
	}
	t.Cleanup(func() {
		keyringSet, keyringGet, keyringDelete = origSet, origGet, origDelete
	})
	return store
}

// get reports the stored secret of a key.
func (f *fakeKeyring) get(key string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	secret, ok := f.entries[key]
	return secret, ok
}

// deletedKeys reports the keys that were deleted.
func (f *fakeKeyring) deletedKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.deleted))
	copy(out, f.deleted)
	return out
}

// wasDeleted reports whether a key was deleted.
func (f *fakeKeyring) wasDeleted(key string) bool {
	for _, deleted := range f.deletedKeys() {
		if deleted == key {
			return true
		}
	}
	return false
}

// sharedRoster builds two aliases of the SAME app_id: one that holds the
// credential and one that does not. The order decides which bug bites, so
// both orders are exercised.
func sharedRoster(order []string) []Account {
	holder := Account{Alias: "prod", AppID: "wx-shared", AppSecret: "shared-secret", Source: "config"}
	holderless := Account{Alias: "mirror", AppID: "wx-shared", Source: "config"}
	if order[0] == "mirror" {
		return []Account{holderless, holder}
	}
	return []Account{holder, holderless}
}

// TestSaveKeepsTheSharedSecretWhenAnotherAliasHoldsIt is the regression for
// the P2 review finding: the stored secret is keyed by app_id, so every alias
// of the same Official Account shares ONE entry. Saving a configuration in
// which one alias holds no credential must not drop the entry the other alias
// still needs.
//
// The roster order decides whether the bug bites: the credential-less alias
// deletes the shared entry when it is saved AFTER the alias that holds one.
func TestSaveKeepsTheSharedSecretWhenAnotherAliasHoldsIt(t *testing.T) {
	for _, order := range [][]string{{"prod", "mirror"}, {"mirror", "prod"}} {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			resetConfigDirForKeyringTest(t)
			store := useFakeKeyring(t)
			cfg := &Config{DefaultAccount: "prod", Accounts: sharedRoster(order)}
			if err := Save(cfg); err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			secret, ok := store.get(keyringAccountKey("wx-shared"))
			if !ok {
				t.Fatalf("the shared keyring entry was dropped: %v", store.deletedKeys())
			}
			if secret != "shared-secret" {
				t.Fatalf("the shared keyring entry holds %q", secret)
			}
			// A re-read must still find the credential on the alias that
			// holds it.
			loaded, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			holder := accountByAlias(t, loaded, "prod")
			if holder.AppSecret != "shared-secret" {
				t.Fatalf("prod = %+v, want its credential", holder)
			}
		})
	}
}

// TestSignInKeepsTheSharedSecretOfAnotherAlias covers the sign-in path: a
// credential that is (re)stored for one alias must not drop the entry another
// alias of the same app_id still uses.
func TestSignInKeepsTheSharedSecretOfAnotherAlias(t *testing.T) {
	for _, order := range [][]string{{"prod", "mirror"}, {"mirror", "prod"}} {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			resetConfigDirForKeyringTest(t)
			store := useFakeKeyring(t)
			cfg := &Config{DefaultAccount: "prod", Accounts: sharedRoster(order)}
			if err := Save(cfg); err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			loaded, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			// Sign in again for the alias that holds the credential.
			if err := AddOrUpdateAccount(loaded, Account{
				Alias: "prod", AppID: "wx-shared", AppSecret: "shared-secret", Source: "config",
			}, false); err != nil {
				t.Fatalf("AddOrUpdateAccount() error = %v", err)
			}
			if err := Save(loaded); err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			secret, ok := store.get(keyringAccountKey("wx-shared"))
			if !ok {
				t.Fatalf("the sign-in dropped the shared keyring entry: %v", store.deletedKeys())
			}
			if secret != "shared-secret" {
				t.Fatalf("the shared keyring entry holds %q", secret)
			}
		})
	}
}

// TestLogoutKeepsTheSharedSecretOfAnotherAlias covers the sign-out path:
// signing one alias out must not take the other alias's credential with it,
// because both share one stored secret.
func TestLogoutKeepsTheSharedSecretOfAnotherAlias(t *testing.T) {
	for _, order := range [][]string{{"prod", "mirror"}, {"mirror", "prod"}} {
		t.Run(strings.Join(order, "-"), func(t *testing.T) {
			resetConfigDirForKeyringTest(t)
			store := useFakeKeyring(t)
			cfg := &Config{
				DefaultAccount: "prod",
				Accounts: []Account{
					{Alias: "prod", AppID: "wx-shared", AppSecret: "shared-secret", Source: "config"},
					{Alias: "mirror", AppID: "wx-shared", AppSecret: "shared-secret", Source: "config"},
				},
			}
			if order[0] == "mirror" {
				cfg.Accounts[0], cfg.Accounts[1] = cfg.Accounts[1], cfg.Accounts[0]
			}
			if err := Save(cfg); err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			loaded, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if _, ok := LogoutAccount(loaded, "mirror"); !ok {
				t.Fatal("LogoutAccount() did not find the alias")
			}
			if store.wasDeleted(keyringAccountKey("wx-shared")) {
				t.Fatalf("the sign-out deleted the shared keyring entry: %v", store.deletedKeys())
			}
			if err := Save(loaded); err != nil {
				t.Fatalf("Save() error = %v", err)
			}
			if _, ok := store.get(keyringAccountKey("wx-shared")); !ok {
				t.Fatalf("the shared keyring entry was dropped: %v", store.deletedKeys())
			}
			// A re-read: prod keeps its credential, mirror is credential-less.
			reloaded, err := Load()
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if holder := accountByAlias(t, reloaded, "prod"); holder.AppSecret != "shared-secret" {
				t.Fatalf("prod = %+v, want its credential", holder)
			}
			if signedOut := accountByAlias(t, reloaded, "mirror"); signedOut.AppSecret != "" {
				t.Fatalf("mirror = %+v, want it credential-less", signedOut)
			}
		})
	}
}

// TestRemoveKeepsTheSharedSecretOfAnotherAlias covers the purge path: the
// account entry goes, but the shared secret stays as long as another alias of
// the same app_id holds it.
func TestRemoveKeepsTheSharedSecretOfAnotherAlias(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	store := useFakeKeyring(t)
	cfg := &Config{
		DefaultAccount: "prod",
		Accounts: []Account{
			{Alias: "prod", AppID: "wx-shared", AppSecret: "shared-secret", Source: "config"},
			{Alias: "mirror", AppID: "wx-shared", AppSecret: "shared-secret", Source: "config"},
		},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !RemoveAccount(loaded, "mirror") {
		t.Fatal("RemoveAccount() did not find the alias")
	}
	if store.wasDeleted(keyringAccountKey("wx-shared")) {
		t.Fatalf("the purge deleted the shared keyring entry: %v", store.deletedKeys())
	}
	if err := Save(loaded); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, ok := store.get(keyringAccountKey("wx-shared")); !ok {
		t.Fatalf("the shared keyring entry was dropped: %v", store.deletedKeys())
	}
	reloaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if holder := accountByAlias(t, reloaded, "prod"); holder.AppSecret != "shared-secret" {
		t.Fatalf("prod = %+v, want its credential", holder)
	}
}

// TestLogoutDropsTheSecretWhenNoAliasHoldsIt keeps the existing contract: a
// sign-out of the last alias of an account really drops the stored secret,
// and the alias stays in the roster, credential-less.
func TestLogoutDropsTheSecretWhenNoAliasHoldsIt(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	store := useFakeKeyring(t)
	cfg := &Config{
		DefaultAccount: "prod",
		Accounts:       []Account{{Alias: "prod", AppID: "wx-single", AppSecret: "single-secret", Source: "config"}},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if _, ok := LogoutAccount(loaded, "prod"); !ok {
		t.Fatal("LogoutAccount() did not find the alias")
	}
	if err := Save(loaded); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, ok := store.get(keyringAccountKey("wx-single")); ok {
		t.Fatal("the stored secret survived the sign-out of the last alias")
	}
	reloaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(reloaded.Accounts) != 1 {
		t.Fatalf("reloaded = %+v, want the alias to stay in the roster", reloaded.Accounts)
	}
	if reloaded.Accounts[0].AppSecret != "" {
		t.Fatalf("the signed-out account still holds a credential: %+v", reloaded.Accounts[0])
	}
}

// TestRemoveDropsTheSecretWhenNoAliasHoldsIt is the same contract for the
// purge path.
func TestRemoveDropsTheSecretWhenNoAliasHoldsIt(t *testing.T) {
	resetConfigDirForKeyringTest(t)
	store := useFakeKeyring(t)
	cfg := &Config{
		DefaultAccount: "prod",
		Accounts:       []Account{{Alias: "prod", AppID: "wx-single", AppSecret: "single-secret", Source: "config"}},
	}
	if err := Save(cfg); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !RemoveAccount(loaded, "prod") {
		t.Fatal("RemoveAccount() did not find the alias")
	}
	if err := Save(loaded); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if _, ok := store.get(keyringAccountKey("wx-single")); ok {
		t.Fatal("the stored secret survived the purge of the last alias")
	}
}

// accountByAlias returns the roster entry of one alias.
func accountByAlias(t *testing.T, cfg *Config, alias string) Account {
	t.Helper()
	for _, a := range cfg.Accounts {
		if a.Alias == alias {
			return a
		}
	}
	t.Fatalf("alias %q is not configured: %+v", alias, cfg.Accounts)
	return Account{}
}
