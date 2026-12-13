package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// envKeyName is the environment variable checked when no key file is usable.
const envKeyName = "ENCRYPTION_KEY"

// rawKeyLen is the length of a Fernet key before base64 encoding.
const rawKeyLen = 32

// asciiWhitespace is the cutset Python's bytes.strip() removes by default.
const asciiWhitespace = " \t\n\r\v\f"

// sensitiveKeys holds every configuration key whose value is encrypted at
// rest; a key missing here is stored as plain text in the database.
var sensitiveKeys = map[string]struct{}{
	"overseerr_api_key": {},
	"seerr_api_key":     {}, // the current name for overseerr_api_key
	"trakt_client_id":   {},
	"tmdb_key":          {},
	"tvdb_key":          {},
	"simkl_client_id":   {},
	"simkl_user_token":  {},
	"gotify_token":      {}, // Gotify app token
}

// IsSensitive reports whether a setting key's value must be encrypted at rest.
// Matching is case-insensitive, like should_encrypt().
func IsSensitive(key string) bool {
	_, ok := sensitiveKeys[strings.ToLower(key)]
	return ok
}

// EncodeKey renders 32 raw key bytes as Python's Fernet key text:
// base64 URL-safe with padding (44 characters).
func EncodeKey(raw []byte) []byte {
	return []byte(base64.URLEncoding.EncodeToString(raw))
}

// DecodeKey accepts the 44-character padded URL-safe form, the 43-character
// unpadded form and the standard-alphabet variant. Any decoded length other
// than 32 bytes is an error.
func DecodeKey(encoded []byte) ([]byte, error) {
	encodings := [...]*base64.Encoding{
		base64.URLEncoding,
		base64.RawURLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
	}
	text := string(encoded)
	for _, enc := range encodings {
		raw, err := enc.DecodeString(text)
		if err != nil {
			continue
		}
		if len(raw) != rawKeyLen {
			return nil, fmt.Errorf("secret: decoded key is %d bytes, want %d", len(raw), rawKeyLen)
		}
		return raw, nil
	}
	return nil, errors.New("secret: key is not valid base64")
}

// GenerateKey returns 32 fresh random bytes.
func GenerateKey() ([]byte, error) {
	raw := make([]byte, rawKeyLen)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// KeyFromFile reads and validates a Fernet key file, trimming surrounding
// ASCII whitespace exactly like Python's read_bytes().strip().
func KeyFromFile(path string) ([]byte, bool) {
	if path == "" {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	trimmed := bytes.Trim(data, asciiWhitespace)
	key, err := DecodeKey(trimmed)
	if err != nil {
		return nil, false
	}
	return key, true
}

// KeyFromEnv reads ENCRYPTION_KEY without trimming and validates it.
func KeyFromEnv() ([]byte, bool) {
	value := os.Getenv(envKeyName)
	if value == "" {
		return nil, false
	}
	key, err := DecodeKey([]byte(value))
	if err != nil {
		return nil, false
	}
	return key, true
}

// EnsureKey resolves the encryption key with Python's precedence: the key file
// first, then ENCRYPTION_KEY, else generate and persist with mode 0600. The
// source is one of "file", "env", "generated" or "ephemeral".
//
// An existing but invalid or unreadable key file is ignored. When persisting
// the generated key fails, the key is still returned with source "ephemeral"
// and a nil error, because Python keeps going in memory.
func EnsureKey(keyFile string) (key []byte, source string, err error) {
	if key, ok := KeyFromFile(keyFile); ok {
		return key, "file", nil
	}
	if key, ok := KeyFromEnv(); ok {
		return key, "env", nil
	}

	key, err = GenerateKey()
	if err != nil {
		return nil, "", err
	}
	if err := persistKey(keyFile, key); err != nil {
		return key, "ephemeral", nil
	}
	return key, "generated", nil
}

// persistKey writes the encoded key with owner-only permissions.
func persistKey(path string, key []byte) error {
	if path == "" {
		return errors.New("secret: empty key file path")
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(path, EncodeKey(key), 0o600); err != nil {
		return err
	}
	// WriteFile honours the umask; chmod makes the mode exact like Python.
	return os.Chmod(path, 0o600)
}
