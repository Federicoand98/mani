package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Federicoand98/mani/internal/sharedfile"
)

type CredentialType string

const (
	CredAPI   CredentialType = "api"
	CredOAuth CredentialType = "oauth"
)

type Credential struct {
	Type      CredentialType `json:"type"`
	Key       string         `json:"key,omitempty"`        // api key
	Refresh   string         `json:"refresh,omitempty"`    // oauth refresh token (long-lived)
	Access    string         `json:"access,omitempty"`     // oauth access token (short-lived)
	ExpiresAt time.Time      `json:"expires_at,omitempty"` // access token expiry
	// OAuth client of a remote MCP server, needed to refresh the token.
	ClientID     string `json:"client_id,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	TokenURL     string `json:"token_url,omitempty"`
}

type Auth struct {
	Providers map[string]Credential `json:"providers"`
	// Secrets are the named values a manifest ${VAR} falls back to when the
	// environment does not define the name.
	Secrets map[string]string `json:"secrets,omitempty"`
	// MCP holds the oauth Credential of each remote MCP server, keyed by its url.
	MCP map[string]Credential `json:"mcp,omitempty"`
}

func AuthPath() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}

	return filepath.Join(base, "mani", "auth.json")
}

func LoadAuth() (Auth, error) {
	a := Auth{Providers: map[string]Credential{}}
	data, err := sharedfile.Read(AuthPath())

	switch {
	case err == nil:
		if err := json.Unmarshal(data, &a); err != nil {
			return a, fmt.Errorf("auth: parse: %w", err)
		}

		if a.Providers == nil {
			a.Providers = map[string]Credential{}
		}
	case errors.Is(err, os.ErrNotExist):

	default:
		return a, fmt.Errorf("auth: read: %w", err)
	}

	return a, nil
}

func SaveAuth(a Auth) error {
	path := AuthPath()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("auth: mkdir: %w", err)
	}

	data, err := json.MarshalIndent(a, "", "	")
	if err != nil {
		return fmt.Errorf("auth: marshal: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("auth: write: %w", err)
	}

	return sharedfile.Replace(tmp, path)
}

var authMu sync.Mutex

// UpdateAuth reads auth.json, applies fn and saves it, so two updates in this
// process never undo each other. An unreadable file is not overwritten.
// ponytail: in-process lock only; a file lock if two mani processes write at once.
func UpdateAuth(fn func(*Auth)) error {
	authMu.Lock()
	defer authMu.Unlock()

	a, err := LoadAuth()
	if err != nil {
		return err
	}
	fn(&a)
	return SaveAuth(a)
}

func (a Auth) Get(provider string) (Credential, bool) {
	cred, ok := a.Providers[provider]
	return cred, ok
}

func (a Auth) Set(provider string, cred Credential) {
	if a.Providers == nil {
		a.Providers = map[string]Credential{}
	}

	a.Providers[provider] = cred
}

func (a Auth) Delete(provider string) {
	delete(a.Providers, provider)
}

func (a Auth) Secret(name string) (string, bool) {
	v, ok := a.Secrets[name]
	return v, ok
}

func (a *Auth) SetSecret(name, value string) {
	if a.Secrets == nil {
		a.Secrets = map[string]string{}
	}

	a.Secrets[name] = value
}

func (a Auth) DeleteSecret(name string) {
	delete(a.Secrets, name)
}

// LookupSecret reads auth.json on every call, so a Secret set from the console
// is seen by the next manifest load. A missing or unreadable file has no Secrets.
func LookupSecret(name string) (string, bool) {
	a, err := LoadAuth()
	if err != nil {
		return "", false
	}

	return a.Secret(name)
}
