package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"time"
	"unicode/utf8"
)

// Fernet wire format constants.
const (
	versionByte   = 0x80
	ivSize        = 16
	hmacSize      = sha256.Size
	headerSize    = 1 + 8 + ivSize // version || timestamp || IV
	minCiphertext = aes.BlockSize  // PKCS#7 always emits at least one block
	minTokenSize  = headerSize + minCiphertext + hmacSize
)

// Cipher performs Fernet-compatible authenticated encryption with a fixed key.
type Cipher struct {
	signingKey []byte // raw[0:16]
	encryptKey []byte // raw[16:32]
}

// NewCipher builds a cipher from 32 raw bytes.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("secret: encryption key must be 32 bytes")
	}
	signing := make([]byte, 16)
	encryption := make([]byte, 16)
	copy(signing, key[0:16])
	copy(encryption, key[16:32])
	return &Cipher{signingKey: signing, encryptKey: encryption}, nil
}

// Encrypt returns the URL-safe base64 (padded) Fernet token.
// Encrypt("") returns ("", nil) without touching the cipher, matching
// Python's encrypt_value() which short-circuits on falsy input.
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if c == nil {
		return "", errors.New("secret: nil cipher")
	}

	block, err := aes.NewCipher(c.encryptKey)
	if err != nil {
		return "", err
	}

	padded := pkcs7Pad([]byte(plaintext), aes.BlockSize)

	// version || timestamp || IV || ciphertext
	buf := make([]byte, headerSize+len(padded))
	buf[0] = versionByte
	binary.BigEndian.PutUint64(buf[1:9], uint64(time.Now().Unix()))
	iv := buf[9:headerSize]
	if _, err := io.ReadFull(rand.Reader, iv); err != nil {
		return "", err
	}
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(buf[headerSize:], padded)

	mac := hmac.New(sha256.New, c.signingKey)
	mac.Write(buf)
	token := mac.Sum(buf)

	return base64.URLEncoding.EncodeToString(token), nil
}

// Decrypt returns "" for every failure mode and never returns an error:
// bad base64, wrong length, bad version, MAC mismatch, bad padding,
// non-UTF-8 plaintext or a different key all collapse to the empty string.
func (c *Cipher) Decrypt(token string) string {
	if token == "" {
		return ""
	}
	if c == nil {
		return ""
	}

	data, ok := decodeToken(token)
	if !ok {
		return ""
	}
	if len(data) < minTokenSize {
		return ""
	}
	if data[0] != versionByte {
		return ""
	}

	signed := data[:len(data)-hmacSize]
	gotMAC := data[len(data)-hmacSize:]

	mac := hmac.New(sha256.New, c.signingKey)
	mac.Write(signed)
	if !hmac.Equal(mac.Sum(nil), gotMAC) {
		return ""
	}

	// Version and timestamp are not validated further: Python passes ttl=None,
	// so the timestamp is decorative.
	iv := signed[9:headerSize]
	ciphertext := signed[headerSize:]
	if len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 {
		return ""
	}

	block, err := aes.NewCipher(c.encryptKey)
	if err != nil {
		return ""
	}
	plaintext := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plaintext, ciphertext)

	plaintext, ok = pkcs7Unpad(plaintext, aes.BlockSize)
	if !ok {
		return ""
	}
	if !utf8.Valid(plaintext) {
		return ""
	}
	return string(plaintext)
}

// decodeToken accepts padded URL-safe, unpadded URL-safe, and the standard
// base64 alphabet, matching Python's urlsafe_b64decode tolerance.
func decodeToken(token string) ([]byte, bool) {
	encodings := [...]*base64.Encoding{
		base64.URLEncoding,
		base64.RawURLEncoding,
		base64.StdEncoding,
		base64.RawStdEncoding,
	}
	for _, enc := range encodings {
		if data, err := enc.DecodeString(token); err == nil {
			return data, true
		}
	}
	return nil, false
}

// pkcs7Pad appends 1..blockSize bytes, always at least one, so a plaintext
// that is an exact multiple of the block size still grows.
func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - len(data)%blockSize
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(padLen)
	}
	return out
}

// pkcs7Unpad validates the padding strictly; any malformed padding fails.
func pkcs7Unpad(data []byte, blockSize int) ([]byte, bool) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, false
	}
	padLen := int(data[len(data)-1])
	if padLen < 1 || padLen > blockSize || padLen > len(data) {
		return nil, false
	}
	for _, b := range data[len(data)-padLen:] {
		if int(b) != padLen {
			return nil, false
		}
	}
	return data[:len(data)-padLen], true
}
