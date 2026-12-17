package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
)

// Keyring three-part pattern (SEC-SPEC §4): app secrets live in the OS
// keyring (Windows Credential Manager / macOS Keychain / Linux Secret
// Service), keyed per app_id; config.json keeps zero secrets, only the
// storage marker. Machine-bound AES file encryption remains as the fallback
// for environments without a keyring service.
const keyringService = "wechat-mp-cli"

// EnvSecretStorage selects the at-rest backend for app secrets.
//
// The default is "auto": the OS keyring is preferred and the machine-bound
// encrypted file is the fallback. Two explicit values pin the backend:
//
//   - "encrypted-file": the OS keyring is never contacted — not written, not
//     read, not deleted. Secrets live encrypted in config.json. This is what a
//     sandboxed or CI environment uses: the macOS keychain backend shells out
//     to /usr/bin/security, which blocks forever when the home directory has
//     no login keychain.
//   - "keyring": the OS keyring is required. A write the keyring refuses is
//     an error instead of a silent fallback to the encrypted file.
//
// The backend is read from the environment, so it is visible across process
// boundaries: a child process inherits it, and a test harness can pin the
// backend for the CLI it drives.
const EnvSecretStorage = "WECHAT_MP_CLI_SECRET_STORAGE"

// Seams: tests override these to avoid touching the real OS keyring.
var (
	keyringSet    = keyring.Set
	keyringGet    = keyring.Get
	keyringDelete = keyring.Delete
)

const (
	storageKeyring       = "keyring"
	storageEncryptedFile = "encrypted-file"
	// storageAuto is the default mode: the keyring first, the encrypted file
	// as the visible fallback.
	storageAuto = "auto"
)

func keyringAccountKey(appID string) string {
	return "app-secret:" + appID
}

// SecretStorageMode returns the effective secret-storage mode: "auto",
// "keyring" or "encrypted-file".
func SecretStorageMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvSecretStorage))) {
	case storageEncryptedFile:
		return storageEncryptedFile
	case storageKeyring:
		return storageKeyring
	default:
		return storageAuto
	}
}

// keyringUsable reports whether the OS keyring may be contacted at all.
func keyringUsable() bool {
	return SecretStorageMode() != storageEncryptedFile
}

// storeSecret writes an app secret to the OS keyring and reports the backend
// that took it.
//
// In "encrypted-file" mode the keyring is not contacted and the caller stores
// the secret encrypted in the config file instead. In "keyring" mode the
// keyring is required, so a refusal is an error and never a silent fallback.
func storeSecret(appID, secret string) (string, error) {
	if !keyringUsable() {
		return storageEncryptedFile, nil
	}
	err := keyringSet(keyringService, keyringAccountKey(appID), secret)
	switch SecretStorageMode() {
	case storageKeyring:
		if err != nil {
			return "", fmt.Errorf("storing the app secret in the OS keyring: %w", err)
		}
		return storageKeyring, nil
	default:
		if err == nil {
			return storageKeyring, nil
		}
		return storageEncryptedFile, nil
	}
}

// readSecret reads an app secret from the OS keyring.
func readSecret(appID string) (string, error) {
	if !keyringUsable() {
		return "", fmt.Errorf("%s=%s forbids access to the OS keyring", EnvSecretStorage, storageEncryptedFile)
	}
	return keyringGet(keyringService, keyringAccountKey(appID))
}

// deleteSecret removes an app secret from the OS keyring. It is a no-op when
// the keyring is not in use.
func deleteSecret(appID string) {
	if !keyringUsable() {
		return
	}
	_ = keyringDelete(keyringService, keyringAccountKey(appID))
}
