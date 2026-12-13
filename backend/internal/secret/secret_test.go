package secret

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixedKeyRaw is bytes(range(32)), the key used for every Python interop fixture.
var fixedKeyRaw = []byte{
	0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
	0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f,
	0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17,
	0x18, 0x19, 0x1a, 0x1b, 0x1c, 0x1d, 0x1e, 0x1f,
}

func newFixedCipher(t *testing.T) *Cipher {
	t.Helper()
	c, err := NewCipher(fixedKeyRaw)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return c
}

func TestRoundTrip(t *testing.T) {
	c := newFixedCipher(t)

	plaintexts := []string{
		"",
		"a",
		"apptoken",
		"0123456789abcdef",                 // exactly one AES block
		"0123456789abcdef0123456789abcdef", // two blocks, padding must still be added
		"wachtwoord-é-ü-日本語",
		strings.Repeat("x", 1000),
	}

	for _, pt := range plaintexts {
		token, err := c.Encrypt(pt)
		if err != nil {
			t.Fatalf("Encrypt(%q): %v", pt, err)
		}
		if pt == "" {
			if token != "" {
				t.Fatalf("Encrypt(\"\") = %q, want empty", token)
			}
			if got := c.Decrypt(token); got != "" {
				t.Fatalf("Decrypt(\"\") = %q, want empty", got)
			}
			continue
		}
		if got := c.Decrypt(token); got != pt {
			t.Fatalf("round trip: Decrypt(Encrypt(%q)) = %q", pt, got)
		}
	}
}

// Encrypt must not need a cipher for the empty string.
func TestEncryptEmptyWithNilCipher(t *testing.T) {
	var c *Cipher
	token, err := c.Encrypt("")
	if err != nil || token != "" {
		t.Fatalf("(*Cipher)(nil).Encrypt(\"\") = (%q, %v), want (\"\", nil)", token, err)
	}
	if got := c.Decrypt("anything"); got != "" {
		t.Fatalf("(*Cipher)(nil).Decrypt = %q, want empty", got)
	}
}

// Interop fixtures generated with:
//
//	python3 -c 'import base64; from cryptography.fernet import Fernet; \
//	  k=base64.urlsafe_b64encode(bytes(range(32))); f=Fernet(k); \
//	  print(k.decode()); [print(repr(p), f.encrypt(p.encode()).decode()) \
//	  for p in ["", "apptoken", "01234567890123456789012345678901", "wachtwoord-é-ü-日本語"]]'
//
// cryptography version at generation time: 46.x, Python 3.12.
var pythonFixtures = []struct {
	plaintext string
	token     string
}{
	{"", "gAAAAABrHnYp3TNCHbEsXHGSCnxBAMGaoU-heA7W9rObJ2S30ir_3MyO2jd8XuVFVCTlD3H5aks5gyvt7hbhYrtuHJV2g_KAsw=="},
	{"apptoken", "gAAAAABrHnYpqZ8H6fST9R7HjoVr2ZTY2AIi9EsWUYRn4H2ucD1Pr0rGFz_CA1j_PCx3yWseSzFiydemhZDoUdHoT0Hj3kihLw=="},
	{"01234567890123456789012345678901", "gAAAAABrHnYpQPe3U_qhR-zgKFJ8U6MA5D4Jy6o48AyWRn6oARkU4id8w5vdtrlfMTO4twtX1NHGInvioqvmaD-zsjhrvylCLeA7yTtGb1h8FhBHKXyNZ7A2n13PaLBsk0nUpplKUIxd"},
	{"wachtwoord-é-ü-日本語", "gAAAAABrHnYpROn9NwF5PNLeXKPpcbAW-cbB0fgzh9s9N_72-ol0jhe6U-lNEFRm7hNXXQP3K4Ne7rQc4oBapWKYg_AgDhLze5eT62QiPLUaCmbAftesEy4="},
}

func TestInteropIn(t *testing.T) {
	c := newFixedCipher(t)
	for _, fx := range pythonFixtures {
		if got := c.Decrypt(fx.token); got != fx.plaintext {
			t.Errorf("Decrypt(python token for %q) = %q", fx.plaintext, got)
		}
	}
}

// TestInteropOut checks the shape of a Go token and that it round-trips here.
// The Python-facing half was verified once, out of band, with a throwaway test
// file (since deleted) that logged Encrypt("interop-out-✓-apptoken") under the
// fixed key, followed by:
//
//	python3 -c 'import base64; from cryptography.fernet import Fernet; \
//	  f=Fernet(base64.urlsafe_b64encode(bytes(range(32)))); \
//	  print(repr(f.decrypt(b"<token from the test log>").decode()))'
//
// which printed 'interop-out-✓-apptoken'. That check is not part of the suite
// because it would make the tests depend on python3.
func TestInteropOut(t *testing.T) {
	c := newFixedCipher(t)
	const pt = "interop-out-✓-apptoken"
	token, err := c.Encrypt(pt)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	raw, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("token is not padded URL-safe base64: %v", err)
	}
	if len(raw) < 73 {
		t.Fatalf("token raw length %d, want >= 73", len(raw))
	}
	if raw[0] != 0x80 {
		t.Fatalf("version byte = %#x, want 0x80", raw[0])
	}
	if (len(raw)-25-32)%16 != 0 {
		t.Fatalf("ciphertext section %d not a multiple of 16", len(raw)-25-32)
	}
	if got := c.Decrypt(token); got != pt {
		t.Fatalf("round trip = %q, want %q", got, pt)
	}
}

func TestDecryptAcceptsAlphabets(t *testing.T) {
	c := newFixedCipher(t)
	const pt = "apptoken"
	token, err := c.Encrypt(pt)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	raw, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	variants := map[string]string{
		"padded urlsafe":    base64.URLEncoding.EncodeToString(raw),
		"unpadded urlsafe":  base64.RawURLEncoding.EncodeToString(raw),
		"padded standard":   base64.StdEncoding.EncodeToString(raw),
		"unpadded standard": base64.RawStdEncoding.EncodeToString(raw),
	}
	for name, variant := range variants {
		if got := c.Decrypt(variant); got != pt {
			t.Errorf("%s: Decrypt = %q, want %q", name, got, pt)
		}
	}
}

func TestDecryptRejections(t *testing.T) {
	c := newFixedCipher(t)

	valid, err := c.Encrypt("apptoken")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	raw, err := base64.URLEncoding.DecodeString(valid)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	tamperedMAC := append([]byte(nil), raw...)
	tamperedMAC[len(tamperedMAC)-1] ^= 0xff

	tamperedBody := append([]byte(nil), raw...)
	tamperedBody[20] ^= 0xff

	badVersion := append([]byte(nil), raw...)
	badVersion[0] = 0x01

	truncated := append([]byte(nil), raw[:40]...)

	otherKey, err := NewCipher(bytes.Repeat([]byte{0x42}, 32))
	if err != nil {
		t.Fatalf("NewCipher(other): %v", err)
	}

	cases := map[string]struct {
		token string
		c     *Cipher
	}{
		"tampered mac":        {base64.URLEncoding.EncodeToString(tamperedMAC), c},
		"tampered body":       {base64.URLEncoding.EncodeToString(tamperedBody), c},
		"truncated":           {base64.URLEncoding.EncodeToString(truncated), c},
		"version byte 0x01":   {base64.URLEncoding.EncodeToString(badVersion), c},
		"garbage base64":      {"!!!not base64!!!", c},
		"raw bytes not token": {string(raw), c},
		"short base64":        {"AAAA", c},
		"different key":       {valid, otherKey},
		"empty":               {"", c},
	}

	for name, tc := range cases {
		if got := tc.c.Decrypt(tc.token); got != "" {
			t.Errorf("%s: Decrypt = %q, want empty", name, got)
		}
	}
}

func TestNewCipherKeyLength(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33, 64} {
		if _, err := NewCipher(make([]byte, n)); err == nil {
			t.Errorf("NewCipher(%d bytes) succeeded, want error", n)
		}
	}
}

func TestEncodeDecodeKey(t *testing.T) {
	encoded := EncodeKey(fixedKeyRaw)
	if len(encoded) != 44 {
		t.Fatalf("EncodeKey length = %d, want 44", len(encoded))
	}

	unpadded := bytes.TrimRight(encoded, "=")
	standard := bytes.ReplaceAll(encoded, []byte("-"), []byte("+"))
	standard = bytes.ReplaceAll(standard, []byte("_"), []byte("/"))

	accepted := map[string][]byte{
		"padded urlsafe":   encoded,
		"unpadded urlsafe": unpadded,
		"padded standard":  standard,
		"unpadded std":     bytes.TrimRight(standard, "="),
	}
	for name, form := range accepted {
		got, err := DecodeKey(form)
		if err != nil {
			t.Errorf("%s: DecodeKey error: %v", name, err)
			continue
		}
		if !bytes.Equal(got, fixedKeyRaw) {
			t.Errorf("%s: DecodeKey = %x, want %x", name, got, fixedKeyRaw)
		}
	}

	rejected := map[string][]byte{
		"31 raw bytes": EncodeKey(make([]byte, 31)),
		"33 raw bytes": EncodeKey(make([]byte, 33)),
		"non-base64":   []byte("this is not base64 !!!"),
		"empty":        nil,
	}
	for name, form := range rejected {
		if got, err := DecodeKey(form); err == nil {
			t.Errorf("%s: DecodeKey = %x, want error", name, got)
		}
	}
}

func TestGenerateKey(t *testing.T) {
	a, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	b, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if len(a) != 32 || len(b) != 32 {
		t.Fatalf("key lengths = %d, %d, want 32, 32", len(a), len(b))
	}
	if bytes.Equal(a, b) {
		t.Fatal("two generated keys are identical")
	}
}

func TestMask(t *testing.T) {
	cases := map[string]string{
		"":      "",
		"a":     "*",
		"abc":   "***",
		"abcd":  "****",
		"abcde": "*bcde",
		// Python's mask_sensitive_value shows the last 4 characters, so this is
		// "****oken" (the task brief's "****token" example contradicts its own
		// n-4 rule; encryption.py wins).
		"apptoken":      "****oken",
		"secretvalue12": "*********ue12",
		"ééééé":         "*éééé",
		"日本語のテスト":       "***のテスト",
	}
	for in, want := range cases {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsMasked(t *testing.T) {
	cases := map[string]bool{
		"":             false,
		"***":          false,
		"****":         true,
		"****abcd":     true,
		"abcd":         false,
		"***a":         false,
		"*********e12": true,
	}
	for in, want := range cases {
		if got := IsMasked(in); got != want {
			t.Errorf("IsMasked(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestIsSensitive(t *testing.T) {
	sensitive := []string{
		"overseerr_api_key",
		"seerr_api_key",
		"trakt_client_id",
		"tmdb_key",
		"tvdb_key",
		"simkl_client_id",
		"simkl_user_token",
		"gotify_token",
	}
	for _, key := range sensitive {
		if !IsSensitive(key) {
			t.Errorf("IsSensitive(%q) = false, want true", key)
		}
		if !IsSensitive(strings.ToUpper(key)) {
			t.Errorf("IsSensitive(%q) = false, want true (case-insensitive)", strings.ToUpper(key))
		}
	}

	for _, key := range []string{"overseerr_url", "", "tmdb", "gotify_url", "seerr_api_key "} {
		if IsSensitive(key) {
			t.Errorf("IsSensitive(%q) = true, want false", key)
		}
	}
}

func TestKeyFromFileAndEnv(t *testing.T) {
	t.Setenv("ENCRYPTION_KEY", "")

	dir := t.TempDir()
	path := filepath.Join(dir, "key")

	if _, ok := KeyFromFile(path); ok {
		t.Fatal("KeyFromFile(missing) reported ok")
	}

	encoded := EncodeKey(fixedKeyRaw)
	if err := os.WriteFile(path, append(encoded, '\n', ' ', '\t'), 0o600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	got, ok := KeyFromFile(path)
	if !ok {
		t.Fatal("KeyFromFile(valid, padded with whitespace) reported not ok")
	}
	if !bytes.Equal(got, fixedKeyRaw) {
		t.Fatalf("KeyFromFile = %x, want %x", got, fixedKeyRaw)
	}

	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatalf("write invalid key file: %v", err)
	}
	if _, ok := KeyFromFile(path); ok {
		t.Fatal("KeyFromFile(invalid) reported ok")
	}

	// Env: untrimmed valid value works, surrounding spaces do not.
	t.Setenv("ENCRYPTION_KEY", string(encoded))
	if got, ok := KeyFromEnv(); !ok || !bytes.Equal(got, fixedKeyRaw) {
		t.Fatalf("KeyFromEnv(valid) = (%x, %v)", got, ok)
	}
	t.Setenv("ENCRYPTION_KEY", " "+string(encoded)+"\n")
	if _, ok := KeyFromEnv(); ok {
		t.Fatal("KeyFromEnv accepted a value with surrounding whitespace")
	}
	t.Setenv("ENCRYPTION_KEY", "")
	if _, ok := KeyFromEnv(); ok {
		t.Fatal("KeyFromEnv accepted an empty value")
	}
}

func TestEnsureKey(t *testing.T) {
	t.Run("generates and persists when nothing set", func(t *testing.T) {
		t.Setenv("ENCRYPTION_KEY", "")
		path := filepath.Join(t.TempDir(), "nested", "dir", ".encryption_key")

		key, source, err := EnsureKey(path)
		if err != nil {
			t.Fatalf("EnsureKey: %v", err)
		}
		if source != "generated" {
			t.Fatalf("source = %q, want generated", source)
		}
		if len(key) != 32 {
			t.Fatalf("key length = %d, want 32", len(key))
		}

		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat key file: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("key file mode = %o, want 600", perm)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read key file: %v", err)
		}
		if len(data) != 44 {
			t.Fatalf("key file length = %d, want 44", len(data))
		}
		if !bytes.Equal(data, EncodeKey(key)) {
			t.Fatalf("key file %q does not match returned key", data)
		}

		// A second call must reuse the persisted key.
		again, source, err := EnsureKey(path)
		if err != nil || source != "file" {
			t.Fatalf("second EnsureKey = (%x, %q, %v), want file", again, source, err)
		}
		if !bytes.Equal(again, key) {
			t.Fatal("second EnsureKey returned a different key")
		}
	})

	t.Run("env wins when no file", func(t *testing.T) {
		envKey := bytes.Repeat([]byte{0x11}, 32)
		t.Setenv("ENCRYPTION_KEY", string(EncodeKey(envKey)))
		path := filepath.Join(t.TempDir(), ".encryption_key")

		key, source, err := EnsureKey(path)
		if err != nil {
			t.Fatalf("EnsureKey: %v", err)
		}
		if source != "env" {
			t.Fatalf("source = %q, want env", source)
		}
		if !bytes.Equal(key, envKey) {
			t.Fatalf("key = %x, want %x", key, envKey)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("key file was written when env was used: %v", err)
		}
	})

	t.Run("file wins over env", func(t *testing.T) {
		envKey := bytes.Repeat([]byte{0x22}, 32)
		t.Setenv("ENCRYPTION_KEY", string(EncodeKey(envKey)))
		path := filepath.Join(t.TempDir(), ".encryption_key")
		if err := os.WriteFile(path, EncodeKey(fixedKeyRaw), 0o600); err != nil {
			t.Fatalf("write key file: %v", err)
		}

		key, source, err := EnsureKey(path)
		if err != nil {
			t.Fatalf("EnsureKey: %v", err)
		}
		if source != "file" {
			t.Fatalf("source = %q, want file", source)
		}
		if !bytes.Equal(key, fixedKeyRaw) {
			t.Fatalf("key = %x, want the file key", key)
		}
	})

	t.Run("invalid file falls through to env", func(t *testing.T) {
		envKey := bytes.Repeat([]byte{0x33}, 32)
		t.Setenv("ENCRYPTION_KEY", string(EncodeKey(envKey)))
		path := filepath.Join(t.TempDir(), ".encryption_key")
		if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
			t.Fatalf("write key file: %v", err)
		}

		key, source, err := EnsureKey(path)
		if err != nil {
			t.Fatalf("EnsureKey: %v", err)
		}
		if source != "env" {
			t.Fatalf("source = %q, want env", source)
		}
		if !bytes.Equal(key, envKey) {
			t.Fatalf("key = %x, want %x", key, envKey)
		}
	})

	t.Run("invalid file and no env overwrites the file", func(t *testing.T) {
		t.Setenv("ENCRYPTION_KEY", "")
		path := filepath.Join(t.TempDir(), ".encryption_key")
		if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
			t.Fatalf("write key file: %v", err)
		}

		key, source, err := EnsureKey(path)
		if err != nil {
			t.Fatalf("EnsureKey: %v", err)
		}
		if source != "generated" {
			t.Fatalf("source = %q, want generated", source)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read key file: %v", err)
		}
		if !bytes.Equal(data, EncodeKey(key)) {
			t.Fatalf("file was not overwritten with the new key: %q", data)
		}
	})

	t.Run("persist failure is ephemeral with nil error", func(t *testing.T) {
		t.Setenv("ENCRYPTION_KEY", "")
		// A path whose parent is an existing regular file cannot be created.
		dir := t.TempDir()
		blocker := filepath.Join(dir, "blocker")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatalf("write blocker: %v", err)
		}

		key, source, err := EnsureKey(filepath.Join(blocker, "key"))
		if err != nil {
			t.Fatalf("EnsureKey returned error: %v", err)
		}
		if source != "ephemeral" {
			t.Fatalf("source = %q, want ephemeral", source)
		}
		if len(key) != 32 {
			t.Fatalf("key length = %d, want 32", len(key))
		}
	})
}
