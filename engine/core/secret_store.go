package mywant

import (
	"encoding/json"
	"mywant/engine/safefile"
	"os"
	"path/filepath"
	"sync"
)

// Secrets kept out of want state live in ~/.mywant/secrets/<namespace>.json (chmod 600, by want id):
// LoadSecretField / SaveSecretField / ClearSecret — the same place the Spotify plugin uses.

var secretStoreMu sync.Mutex

// SecretsDir returns ~/.mywant/secrets.
func SecretsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".mywant", "secrets")
}

func secretFilePath(namespace string) string {
	dir := SecretsDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, namespace+".json")
}

type secretFile map[string]map[string]string // wantID -> field -> value

func readSecretFile(namespace string) secretFile {
	p := secretFilePath(namespace)
	if p == "" {
		return secretFile{}
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return secretFile{}
	}
	var m secretFile
	if json.Unmarshal(b, &m) != nil || m == nil {
		return secretFile{}
	}
	return m
}

func writeSecretFile(namespace string, m secretFile) error {
	p := secretFilePath(namespace)
	if p == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := safefile.Write(p, out, 0o600); err != nil {
		return err
	}
	return os.Chmod(p, 0o600)
}

// LoadSecretField returns the stored value, or "" if none.
func LoadSecretField(namespace, wantID, field string) string {
	secretStoreMu.Lock()
	defer secretStoreMu.Unlock()
	return readSecretFile(namespace)[wantID][field]
}

// SaveSecretField writes one field for one want, leaving other fields/wants intact.
func SaveSecretField(namespace, wantID, field, value string) error {
	secretStoreMu.Lock()
	defer secretStoreMu.Unlock()
	m := readSecretFile(namespace)
	if m[wantID] == nil {
		m[wantID] = map[string]string{}
	}
	m[wantID][field] = value
	return writeSecretFile(namespace, m)
}

// ClearSecret drops every field for one want.
func ClearSecret(namespace, wantID string) error {
	secretStoreMu.Lock()
	defer secretStoreMu.Unlock()
	m := readSecretFile(namespace)
	if _, ok := m[wantID]; !ok {
		return nil
	}
	delete(m, wantID)
	return writeSecretFile(namespace, m)
}
