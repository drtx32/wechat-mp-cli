package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Pending login store.
//
// `auth login` is a write command, so it follows the repo's dry-run ->
// confirm contract: the guided flow collects and VERIFIES the credential
// during --dry-run, and the --confirm step is what actually persists it.
// Carrying the verified AppSecret from one process to the other is the only
// thing this store does.
//
// It therefore holds at most ONE record, encrypted with the same
// machine-bound AES-GCM key the config file already uses for its fallback
// secret storage, written 0600, expiring quickly, and deleted as soon as it is
// consumed. Nothing else in the tool depends on it.

const pendingLoginTTL = 15 * time.Minute

// PendingLogin is a credential that passed a fresh token authentication and
// is waiting for the --confirm step to persist it.
type PendingLogin struct {
	ID          string
	Alias       string
	AppID       string
	AppSecret   string
	Proxy       string
	MakeDefault bool
	// AccessToken is the token minted by the verification request. It is
	// cached on save so the first business command after login does not mint
	// a second token.
	AccessToken string
	// TokenExpiresAt is the ABSOLUTE expiry of that token, fixed when the
	// verification happened. It is deliberately not recomputed at confirm
	// time: waiting between --dry-run and --confirm must not extend the
	// token's lifetime beyond what WeChat granted.
	TokenExpiresAt time.Time
	// ExpiresIn is the lifetime WeChat reported, kept for reporting only.
	ExpiresIn int
	CreatedAt time.Time
	ExpiresAt time.Time
}

type diskPendingLogin struct {
	ID           string `json:"id"`
	Alias        string `json:"alias"`
	AppID        string `json:"app_id"`
	AppSecretEnc string `json:"app_secret_enc"`
	Proxy        string `json:"proxy,omitempty"`
	// ProxyPasswordEnc holds the encrypted password of the staged proxy URL.
	// A proxy URL may carry a password, and that password is a credential:
	// it must not sit on disk in clear text.
	ProxyPasswordEnc string `json:"proxy_password_enc,omitempty"`
	MakeDefault      bool   `json:"make_default,omitempty"`
	// AccessTokenEnc is the verification token, encrypted with the same
	// machine-bound key as the AppSecret. A bearer token is a usable
	// credential, so it must never sit on disk in clear text.
	AccessTokenEnc string `json:"access_token_enc,omitempty"`
	// TokenExpiresAt is the absolute expiry of the verification token.
	TokenExpiresAt time.Time `json:"token_expires_at,omitempty"`
	ExpiresIn      int       `json:"expires_in,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// ErrNoPendingLogin reports that there is nothing to confirm — either no
// login was staged or the staged one expired.
var ErrNoPendingLogin = errors.New("no pending login")

// pendingLoginPath returns the path of the pending-login store.
func pendingLoginPath() string {
	return filepath.Join(Dir(), "pending-login.json")
}

// SavePendingLogin stages a verified credential for the --confirm step. It
// replaces any previously staged login: only one login may be in flight.
func SavePendingLogin(p *PendingLogin) error {
	if p == nil {
		return errors.New("pending login is required")
	}
	if p.ID == "" {
		id, err := randomID()
		if err != nil {
			return err
		}
		p.ID = id
	}
	now := time.Now().UTC()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	if p.ExpiresAt.IsZero() {
		p.ExpiresAt = now.Add(pendingLoginTTL)
	}
	secretEnc, err := encrypt(p.AppSecret)
	if err != nil {
		return fmt.Errorf("encrypting pending app secret: %w", err)
	}
	tokenEnc := ""
	if p.AccessToken != "" {
		// The access token is a bearer credential: it is encrypted on disk
		// with the same machine-bound key as the app secret.
		tokenEnc, err = encrypt(p.AccessToken)
		if err != nil {
			return fmt.Errorf("encrypting pending access token: %w", err)
		}
	}
	if p.TokenExpiresAt.IsZero() && p.ExpiresIn > 0 {
		p.TokenExpiresAt = now.Add(time.Duration(p.ExpiresIn) * time.Second)
	}
	proxyClear, proxyPassword, _ := splitProxyPassword(p.Proxy)
	disk := diskPendingLogin{
		ID:             p.ID,
		Alias:          p.Alias,
		AppID:          p.AppID,
		AppSecretEnc:   secretEnc,
		Proxy:          proxyClear,
		MakeDefault:    p.MakeDefault,
		AccessTokenEnc: tokenEnc,
		TokenExpiresAt: p.TokenExpiresAt,
		ExpiresIn:      p.ExpiresIn,
		CreatedAt:      p.CreatedAt,
		ExpiresAt:      p.ExpiresAt,
	}
	if proxyPassword != "" {
		enc, err := encrypt(proxyPassword)
		if err != nil {
			return fmt.Errorf("encrypting the pending proxy password: %w", err)
		}
		disk.ProxyPasswordEnc = enc
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding pending login: %w", err)
	}
	// A staged login is a single record that is always replaced wholesale,
	// so an atomic write is enough: no read-modify-write cycle to lock.
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	return writeFileAtomic(pendingLoginPath(), data, 0o600)
}

// LoadPendingLogin returns the staged credential, or ErrNoPendingLogin when
// nothing is staged or the staged record has expired.
func LoadPendingLogin() (*PendingLogin, error) {
	data, err := os.ReadFile(pendingLoginPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoPendingLogin
		}
		return nil, fmt.Errorf("reading pending login: %w", err)
	}
	var disk diskPendingLogin
	if err := json.Unmarshal(data, &disk); err != nil {
		return nil, fmt.Errorf("parsing pending login: %w", err)
	}
	if disk.ID == "" {
		return nil, ErrNoPendingLogin
	}
	if !disk.ExpiresAt.IsZero() && time.Now().After(disk.ExpiresAt) {
		// An expired record is dropped on read so the next --dry-run starts
		// from a clean slate.
		_ = DeletePendingLogin()
		return nil, ErrNoPendingLogin
	}
	secret, err := decrypt(disk.AppSecretEnc)
	if err != nil {
		return nil, fmt.Errorf("decrypting pending app secret: %w", err)
	}
	token := ""
	if disk.AccessTokenEnc != "" {
		token, err = decrypt(disk.AccessTokenEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypting pending access token: %w", err)
		}
	}
	proxy := disk.Proxy
	if disk.ProxyPasswordEnc != "" {
		password, err := decrypt(disk.ProxyPasswordEnc)
		if err != nil {
			return nil, fmt.Errorf("decrypting the pending proxy password: %w", err)
		}
		proxy = joinProxyPassword(proxy, password)
	}
	return &PendingLogin{
		ID:             disk.ID,
		Alias:          disk.Alias,
		AppID:          disk.AppID,
		AppSecret:      secret,
		Proxy:          proxy,
		MakeDefault:    disk.MakeDefault,
		AccessToken:    token,
		TokenExpiresAt: disk.TokenExpiresAt,
		ExpiresIn:      disk.ExpiresIn,
		CreatedAt:      disk.CreatedAt,
		ExpiresAt:      disk.ExpiresAt,
	}, nil
}

// DeletePendingLogin removes the staged credential. It is safe to call when
// nothing is staged.
func DeletePendingLogin() error {
	err := os.Remove(pendingLoginPath())
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// randomID returns a short random hex identifier.
func randomID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generating id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
