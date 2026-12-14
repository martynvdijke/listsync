// Package fcm sends Firebase Cloud Messaging web-push notifications through
// the FCM HTTP v1 REST API using only the standard library.
//
// It is shared by the API's push-test endpoint and the sync engine's
// completion notifier. Everything external (token endpoint, send URL, HTTP
// client, clock) is configurable on Sender so tests can point the flow at
// local httptest servers without contacting Google.
package fcm

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultTokenEndpoint is Google's OAuth2 token endpoint.
	DefaultTokenEndpoint = "https://oauth2.googleapis.com/token"
	// DefaultSendURL is the FCM HTTP v1 send endpoint template.
	DefaultSendURL = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	// DefaultProjectID is used when FCM_PROJECT_ID is not set.
	DefaultProjectID = "apps-c1341"
	// MessagingScope is the OAuth2 scope required for FCM sends.
	MessagingScope = "https://www.googleapis.com/auth/firebase.messaging"
	// Icon is the notification icon served by the Nuxt frontend.
	Icon = "/list-sync-logo.webp"

	// TitleFull is the notification title for a full sync.
	TitleFull = "🎬 ListSync Sync Complete"
	// TitleSingle is the notification title for a single-list sync.
	TitleSingle = "📋 ListSync Single List Complete"
)

// DefaultHTTPClient is used when a Sender has no HTTPClient of its own.
var DefaultHTTPClient = &http.Client{Timeout: 15 * time.Second}

// envValue reads a trimmed environment value, falling back to os.Getenv when
// no getter is supplied.
func envValue(getenv func(string) string, name string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	return strings.TrimSpace(getenv(name))
}

// ServiceAccountFileFrom resolves the service-account path: FCM_SERVICE_ACCOUNT_FILE
// first, then GOOGLE_APPLICATION_CREDENTIALS, matching the Python service.
func ServiceAccountFileFrom(getenv func(string) string) string {
	if value := envValue(getenv, "FCM_SERVICE_ACCOUNT_FILE"); value != "" {
		return value
	}
	return envValue(getenv, "GOOGLE_APPLICATION_CREDENTIALS")
}

// EnabledFrom reports whether FCM_ENABLED is truthy.
func EnabledFrom(getenv func(string) string) bool {
	switch strings.ToLower(envValue(getenv, "FCM_ENABLED")) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// ConfiguredFrom reports whether push is enabled and its service-account file
// exists as a readable file.
func ConfiguredFrom(getenv func(string) string) bool {
	if !EnabledFrom(getenv) {
		return false
	}
	path := ServiceAccountFileFrom(getenv)
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ConfigurationErrorFrom mirrors fcm.configuration_error, returning nil when
// push is ready.
func ConfigurationErrorFrom(getenv func(string) string) *string {
	message := ""
	switch {
	case !EnabledFrom(getenv):
		message = "Push notifications are disabled (set FCM_ENABLED=true)."
	case ServiceAccountFileFrom(getenv) == "":
		message = "FCM_SERVICE_ACCOUNT_FILE is not set."
	default:
		if info, err := os.Stat(ServiceAccountFileFrom(getenv)); err != nil || info.IsDir() {
			message = "The configured service-account file does not exist."
		}
	}
	if message == "" {
		return nil
	}
	return &message
}

// ProjectIDFrom returns FCM_PROJECT_ID, or DefaultProjectID when unset.
func ProjectIDFrom(getenv func(string) string) string {
	if value := envValue(getenv, "FCM_PROJECT_ID"); value != "" {
		return value
	}
	return DefaultProjectID
}

// WebLinkFrom returns the configured FCM_WEB_LINK click target.
func WebLinkFrom(getenv func(string) string) string {
	return envValue(getenv, "FCM_WEB_LINK")
}

// ServiceAccountFile resolves the path from the process environment.
func ServiceAccountFile() string { return ServiceAccountFileFrom(os.Getenv) }

// Enabled reports whether FCM_ENABLED is truthy in the process environment.
func Enabled() bool { return EnabledFrom(os.Getenv) }

// Configured reports readiness from the process environment.
func Configured() bool { return ConfiguredFrom(os.Getenv) }

// ConfigurationError returns the readiness error from the process environment.
func ConfigurationError() *string { return ConfigurationErrorFrom(os.Getenv) }

// ProjectID returns the configured project from the process environment.
func ProjectID() string { return ProjectIDFrom(os.Getenv) }

// WebLink returns FCM_WEB_LINK from the process environment.
func WebLink() string { return WebLinkFrom(os.Getenv) }

// ServiceAccount is the subset of a Firebase service-account JSON file that
// FCM sending needs.
type ServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// LoadServiceAccount reads and decodes a service-account JSON file.
func LoadServiceAccount(path string) (ServiceAccount, error) {
	if strings.TrimSpace(path) == "" {
		return ServiceAccount{}, fmt.Errorf("service account file is empty")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ServiceAccount{}, fmt.Errorf("read service account: %w", err)
	}
	var account ServiceAccount
	if err := json.Unmarshal(raw, &account); err != nil {
		return ServiceAccount{}, fmt.Errorf("decode service account: %w", err)
	}
	return account, nil
}

// Message describes one notification to send to every token.
type Message struct {
	Title string
	Body  string
	Data  map[string]string
}

// SendResult reports the per-token outcome of Send. StaleTokens lists tokens
// FCM rejected as no longer valid; callers should delete them from their store.
type SendResult struct {
	Sent        int
	Failed      int
	Skipped     bool
	StaleTokens []string
}

// Sender authenticates with a service account and sends messages through FCM.
// The OAuth2 access token is cached for the lifetime of the Sender.
type Sender struct {
	// ServiceAccountFile is the path to the Firebase service-account JSON.
	ServiceAccountFile string
	// TokenEndpoint overrides DefaultTokenEndpoint when the account's token_uri
	// is empty.
	TokenEndpoint string
	// SendURL overrides DefaultSendURL; it is formatted with the project ID.
	SendURL string
	// ProjectID overrides DefaultProjectID.
	ProjectID string
	// WebLink is the optional click target; only a valid https URL is sent.
	WebLink string
	// HTTPClient overrides DefaultHTTPClient.
	HTTPClient *http.Client
	// Now overrides time.Now (used for JWT timestamps and cache expiry).
	Now func() time.Time
	// Logger receives send failures; slog.Default when nil.
	Logger *slog.Logger

	mu                sync.Mutex
	cachedAccessToken string
	cachedExpiry      time.Time
}

func (s *Sender) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Sender) client() *http.Client {
	if s != nil && s.HTTPClient != nil {
		return s.HTTPClient
	}
	return DefaultHTTPClient
}

func (s *Sender) logger() *slog.Logger {
	if s != nil && s.Logger != nil {
		return s.Logger
	}
	return slog.Default()
}

func (s *Sender) tokenEndpoint() string {
	if s != nil && strings.TrimSpace(s.TokenEndpoint) != "" {
		return strings.TrimSpace(s.TokenEndpoint)
	}
	return DefaultTokenEndpoint
}

func (s *Sender) sendURL() string {
	if s != nil && strings.TrimSpace(s.SendURL) != "" {
		return strings.TrimSpace(s.SendURL)
	}
	return DefaultSendURL
}

func (s *Sender) projectID() string {
	if s != nil && strings.TrimSpace(s.ProjectID) != "" {
		return strings.TrimSpace(s.ProjectID)
	}
	return DefaultProjectID
}

// base64URL is JWT's unpadded base64url encoding.
func base64URL(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

// signServiceAccountJWT builds the RS256 assertion Google's token endpoint
// expects.
func signServiceAccountJWT(account ServiceAccount, tokenURI string, now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(account.PrivateKey))
	if block == nil {
		return "", fmt.Errorf("service account private_key is not PEM")
	}
	var key *rsa.PrivateKey
	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return "", fmt.Errorf("service account private_key is not RSA")
		}
		key = rsaKey
	} else if parsed, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = parsed
	} else {
		return "", fmt.Errorf("parse service account private_key: %w", err)
	}

	header := base64URL([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iss":   account.ClientEmail,
		"scope": MessagingScope,
		"aud":   tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	if err != nil {
		return "", fmt.Errorf("encode JWT claims: %w", err)
	}
	signingInput := header + "." + base64URL(claims)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign JWT: %w", err)
	}
	return signingInput + "." + base64URL(signature), nil
}

// exchangeServiceAccountToken trades the signed assertion for an access token
// and its lifetime in seconds.
func (s *Sender) exchangeServiceAccountToken(ctx context.Context, tokenURI, assertion string) (string, int, error) {
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := s.client().Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("request access token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, fmt.Errorf("token endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", 0, fmt.Errorf("decode token response: %w", err)
	}
	if payload.AccessToken == "" {
		return "", 0, fmt.Errorf("token endpoint returned no access_token")
	}
	return payload.AccessToken, payload.ExpiresIn, nil
}

// accessToken returns a cached OAuth2 access token, exchanging a fresh JWT
// assertion only when the cached one is missing or near expiry.
func (s *Sender) accessToken(ctx context.Context, account ServiceAccount) (string, error) {
	now := s.now()

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedAccessToken != "" && now.Before(s.cachedExpiry) {
		return s.cachedAccessToken, nil
	}

	tokenURI := strings.TrimSpace(account.TokenURI)
	if tokenURI == "" {
		tokenURI = s.tokenEndpoint()
	}
	assertion, err := signServiceAccountJWT(account, tokenURI, now)
	if err != nil {
		return "", err
	}
	accessToken, expiresIn, err := s.exchangeServiceAccountToken(ctx, tokenURI, assertion)
	if err != nil {
		return "", err
	}
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	lifetime := time.Duration(expiresIn) * time.Second
	// Refresh a little early so an in-flight send never races expiry.
	skew := time.Minute
	if lifetime <= 2*time.Minute {
		skew = lifetime / 10
	}
	s.cachedAccessToken = accessToken
	s.cachedExpiry = now.Add(lifetime - skew)
	return accessToken, nil
}

// validWebLink returns link only when it is an absolute https URL.
func validWebLink(link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return ""
	}
	parsed, err := url.Parse(link)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return ""
	}
	return link
}

// BuildMessage builds the FCM HTTP v1 message payload for one registration
// token. webLink is included as webpush.fcm_options.link only when it is a
// valid https URL.
func BuildMessage(token string, msg Message, webLink string) map[string]any {
	notification := map[string]any{
		"title": msg.Title,
		"body":  msg.Body,
		"icon":  Icon,
	}
	webpush := map[string]any{"notification": notification}
	if link := validWebLink(webLink); link != "" {
		webpush["fcm_options"] = map[string]any{"link": link}
	}
	data := make(map[string]string, len(msg.Data))
	for key, value := range msg.Data {
		data[key] = value
	}
	return map[string]any{
		"message": map[string]any{
			"token":        token,
			"notification": map[string]any{"title": msg.Title, "body": msg.Body},
			"data":         data,
			"webpush":      webpush,
		},
	}
}

// IsStaleTokenResponse reports whether an FCM error response means the
// registration token itself is invalid and should be deleted. It deliberately
// does not treat every INVALID_ARGUMENT as stale: a malformed payload shares
// that status but leaves the token valid.
func IsStaleTokenResponse(status int, body string) bool {
	if status == http.StatusNotFound {
		return true
	}
	if strings.Contains(body, "UNREGISTERED") {
		return true
	}
	return strings.Contains(strings.ToLower(body), "registration token")
}

// Send authenticates and sends one message per token. Service-account or
// authentication failures are returned as an error; per-token failures are
// counted in the result. Tokens FCM reports as invalid are returned in
// SendResult.StaleTokens so the caller can remove them from its store.
func (s *Sender) Send(ctx context.Context, tokens []string, msg Message) (SendResult, error) {
	if s == nil {
		return SendResult{}, fmt.Errorf("nil FCM sender")
	}
	account, err := LoadServiceAccount(s.ServiceAccountFile)
	if err != nil {
		return SendResult{}, err
	}
	if strings.TrimSpace(account.ClientEmail) == "" || strings.TrimSpace(account.PrivateKey) == "" {
		return SendResult{}, fmt.Errorf("service account is missing client_email or private_key")
	}

	accessToken, err := s.accessToken(ctx, account)
	if err != nil {
		return SendResult{}, err
	}

	sendURL := fmt.Sprintf(s.sendURL(), s.projectID())
	client := s.client()
	logger := s.logger()
	result := SendResult{}

	for _, token := range tokens {
		payload, err := json.Marshal(BuildMessage(token, msg, s.WebLink))
		if err != nil {
			result.Failed++
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, sendURL, bytes.NewReader(payload))
		if err != nil {
			result.Failed++
			continue
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			logger.Error("send FCM notification", "error", err)
			result.Failed++
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			result.Sent++
			continue
		}
		result.Failed++
		logger.Error("FCM rejected notification", "status", resp.StatusCode, "body", strings.TrimSpace(string(body)))
		if IsStaleTokenResponse(resp.StatusCode, string(body)) {
			result.StaleTokens = append(result.StaleTokens, token)
		}
	}
	return result, nil
}
