package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

const (
	// SessionCookieName is the same name the Nuxt h3 session used, so a
	// half-migrated deployment does not collide with a second cookie.
	SessionCookieName = "listsync-session"
	// TransactionCookieName holds the OIDC state/nonce/PKCE transaction.
	TransactionCookieName = "listsync-oidc-tx"

	sessionCookiePath     = "/"
	transactionCookiePath = "/auth/oidc"
	transactionTTL        = 10 * time.Minute
)

var (
	// ErrNoSession means the request carried no session cookie.
	ErrNoSession = errors.New("no session cookie")
	// ErrInvalidSession covers malformed, tampered and wrong-key cookies.
	ErrInvalidSession = errors.New("invalid session cookie")
	// ErrExpiredSession means the cookie decoded but its expiry has passed.
	ErrExpiredSession = errors.New("expired session cookie")
	// ErrInvalidTransaction covers a missing, malformed or expired
	// transaction cookie.
	ErrInvalidTransaction = errors.New("invalid OIDC transaction cookie")
)

// Session is the sealed listsync-session payload. It intentionally carries only
// what the static client needs; groups from the ID token are not retained.
type Session struct {
	Email     string `json:"email"`
	Name      string `json:"name,omitempty"`
	Source    string `json:"source"`
	IssuedAt  int64  `json:"issued_at"`
	ExpiresAt int64  `json:"expires_at"`
}

// Transaction is the sealed listsync-oidc-tx payload.
type Transaction struct {
	State        string `json:"state"`
	Nonce        string `json:"nonce"`
	CodeVerifier string `json:"code_verifier"`
	Redirect     string `json:"redirect"`
	CreatedAt    int64  `json:"created_at"`
}

func (a *Authenticator) seal(plain []byte) (string, error) {
	block, err := aes.NewCipher(a.key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (a *Authenticator) open(value string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil, ErrInvalidSession
	}
	block, err := aes.NewCipher(a.key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, ErrInvalidSession
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil {
		return nil, ErrInvalidSession
	}
	return plain, nil
}

func (a *Authenticator) sealJSON(value any) (string, error) {
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return a.seal(plain)
}

func (a *Authenticator) setSession(w http.ResponseWriter, secure bool, session Session) error {
	sealed, err := a.sealJSON(session)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    sealed,
		Path:     sessionCookiePath,
		MaxAge:   int(a.cfg.SessionHours * 3600),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

// ClearSession expires the session cookie. The JSON logout response is written
// by the caller.
func (a *Authenticator) ClearSession(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     sessionCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ResolveSession returns the decoded session when the request carries a valid,
// unexpired cookie. Any malformed, tampered or expired cookie is reported as an
// error so callers can treat it as anonymous instead of failing the request.
func (a *Authenticator) ResolveSession(r *http.Request) (Session, error) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return Session{}, ErrNoSession
	}
	plain, err := a.open(cookie.Value)
	if err != nil {
		return Session{}, ErrInvalidSession
	}
	var session Session
	if err := json.Unmarshal(plain, &session); err != nil {
		return Session{}, ErrInvalidSession
	}
	if session.Email == "" || session.ExpiresAt == 0 {
		return Session{}, ErrInvalidSession
	}
	if time.Now().Unix() >= session.ExpiresAt {
		return Session{}, ErrExpiredSession
	}
	return session, nil
}

func (a *Authenticator) setTransaction(w http.ResponseWriter, secure bool, tx Transaction) error {
	sealed, err := a.sealJSON(tx)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name:     TransactionCookieName,
		Value:    sealed,
		Path:     transactionCookiePath,
		MaxAge:   int(transactionTTL.Seconds()),
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (a *Authenticator) readTransaction(r *http.Request) (Transaction, error) {
	cookie, err := r.Cookie(TransactionCookieName)
	if err != nil || cookie.Value == "" {
		return Transaction{}, ErrInvalidTransaction
	}
	plain, err := a.open(cookie.Value)
	if err != nil {
		return Transaction{}, ErrInvalidTransaction
	}
	var tx Transaction
	if err := json.Unmarshal(plain, &tx); err != nil {
		return Transaction{}, ErrInvalidTransaction
	}
	if tx.State == "" || tx.Nonce == "" || tx.CodeVerifier == "" {
		return Transaction{}, ErrInvalidTransaction
	}
	if tx.CreatedAt == 0 || time.Since(time.Unix(tx.CreatedAt, 0)) > transactionTTL {
		return Transaction{}, ErrInvalidTransaction
	}
	return tx, nil
}

func (a *Authenticator) clearTransaction(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     TransactionCookieName,
		Value:    "",
		Path:     transactionCookiePath,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// keyDerivation hashes an arbitrary-length session password into the 32-byte
// AES-256 key. h3/iron used a KDF over the same password; the cookie is opaque
// to the client either way, so a plain SHA-256 is sufficient here.
func deriveKey(secret string) [32]byte {
	return sha256.Sum256([]byte(secret))
}
