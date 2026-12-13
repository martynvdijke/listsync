package api

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// POST /api/notifications/push/test.
//
// Mirrors list_sync/web/routers/push.py:test_push_notification and
// list_sync/notifications/fcm.py:send_push, but sends through the FCM HTTP v1
// REST API with the standard library only (no firebase-admin dependency).
//
// Everything external is a package-level variable so tests can point the flow
// at local httptest servers without contacting Google.

var (
	pushTokenEndpoint  = "https://oauth2.googleapis.com/token"
	pushFCMSendURL     = "https://fcm.googleapis.com/v1/projects/%s/messages:send"
	pushHTTPClient     = &http.Client{Timeout: 15 * time.Second}
	pushNow            = time.Now
	pushDatabasePath   = defaultPushDatabasePath
	pushListTokens     = listFCMTokensFromDB
	pushMessagingScope = "https://www.googleapis.com/auth/firebase.messaging"
)

const (
	pushTestTitle = "🧪 ListSync Push Test"
	pushTestBody  = "If you can see this, browser push notifications are working."
	pushIcon      = "/list-sync-logo.webp"
)

// defaultPushDatabasePath mirrors the config precedence for the SQLite DB.
func defaultPushDatabasePath() string {
	if path := strings.TrimSpace(os.Getenv("LISTS_SYNC_DB")); path != "" {
		return path
	}
	return filepath.Join("data", "list_sync.db")
}

// listFCMTokensFromDB is database.list_fcm_tokens: newest first, scoped to one
// user when an email is supplied. The API package reads the shared SQLite file
// directly because the store exposes only registration counts.
func listFCMTokensFromDB(ctx context.Context, dbPath, email string) ([]string, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("database path is empty")
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open push token database: %w", err)
	}
	defer db.Close()

	query := "SELECT token FROM fcm_tokens ORDER BY last_seen DESC"
	args := make([]any, 0, 1)
	if email != "" {
		query = "SELECT token FROM fcm_tokens WHERE user_email = ? ORDER BY last_seen DESC"
		args = append(args, email)
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query push tokens: %w", err)
	}
	defer rows.Close()

	tokens := make([]string, 0)
	for rows.Next() {
		var token string
		if err := rows.Scan(&token); err != nil {
			return nil, fmt.Errorf("scan push token: %w", err)
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate push tokens: %w", err)
	}
	return tokens, nil
}

type fcmServiceAccount struct {
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

type fcmSendResult struct {
	Sent    int
	Failed  int
	Skipped bool
}

// base64URL is JWT's unpadded base64url encoding.
func base64URL(value []byte) string {
	return base64.RawURLEncoding.EncodeToString(value)
}

// signServiceAccountJWT builds the RS256 assertion Google's token endpoint
// expects.
func signServiceAccountJWT(account fcmServiceAccount, tokenURI string, now time.Time) (string, error) {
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
		"scope": pushMessagingScope,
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

// exchangeServiceAccountToken trades the signed assertion for an access token.
func exchangeServiceAccountToken(ctx context.Context, tokenURI, assertion string) (string, error) {
	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {assertion},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("build token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := pushHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request access token: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("token endpoint returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("decode token response: %w", err)
	}
	if payload.AccessToken == "" {
		return "", fmt.Errorf("token endpoint returned no access_token")
	}
	return payload.AccessToken, nil
}

// fcmMessage is the FCM HTTP v1 message for one registration token.
func fcmMessage(token string) map[string]any {
	webpush := map[string]any{
		"notification": map[string]any{
			"title": pushTestTitle,
			"body":  pushTestBody,
			"icon":  pushIcon,
		},
	}
	if link := strings.TrimSpace(os.Getenv("FCM_WEB_LINK")); strings.HasPrefix(link, "https://") {
		webpush["fcm_options"] = map[string]any{"link": link}
	}
	return map[string]any{
		"message": map[string]any{
			"token":        token,
			"notification": map[string]any{"title": pushTestTitle, "body": pushTestBody},
			"data":         map[string]string{"type": "test"},
			"webpush":      webpush,
		},
	}
}

// sendFCMPush authenticates and sends one message per token, returning counts
// that match fcm.send_push. An authentication or service-account failure is an
// error so the handler can answer 502.
func (s *server) sendFCMPush(ctx context.Context, email string, tokens []string) (fcmSendResult, error) {
	accountFile := pushServiceAccountFile()
	raw, err := os.ReadFile(accountFile)
	if err != nil {
		return fcmSendResult{}, fmt.Errorf("read service account: %w", err)
	}
	var account fcmServiceAccount
	if err := json.Unmarshal(raw, &account); err != nil {
		return fcmSendResult{}, fmt.Errorf("decode service account: %w", err)
	}
	tokenURI := strings.TrimSpace(account.TokenURI)
	if tokenURI == "" {
		tokenURI = pushTokenEndpoint
	}
	if strings.TrimSpace(account.ClientEmail) == "" || strings.TrimSpace(account.PrivateKey) == "" {
		return fcmSendResult{}, fmt.Errorf("service account is missing client_email or private_key")
	}

	assertion, err := signServiceAccountJWT(account, tokenURI, pushNow())
	if err != nil {
		return fcmSendResult{}, err
	}
	accessToken, err := exchangeServiceAccountToken(ctx, tokenURI, assertion)
	if err != nil {
		return fcmSendResult{}, err
	}

	project := environment("FCM_PROJECT_ID", "apps-c1341")
	sendURL := fmt.Sprintf(pushFCMSendURL, project)

	result := fcmSendResult{}
	for _, token := range tokens {
		payload, err := json.Marshal(fcmMessage(token))
		if err != nil {
			result.Failed++
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, sendURL, strings.NewReader(string(payload)))
		if err != nil {
			result.Failed++
			continue
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Content-Type", "application/json")

		resp, err := pushHTTPClient.Do(req)
		if err != nil {
			s.logger.Error("send FCM test notification", "error", err)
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
		s.logger.Error("FCM rejected test notification", "status", resp.StatusCode, "body", strings.TrimSpace(string(body)))
		// Unregistered / invalid tokens are dropped, as firebase_admin does.
		if resp.StatusCode == http.StatusNotFound || strings.Contains(string(body), "UNREGISTERED") || strings.Contains(string(body), "INVALID_ARGUMENT") {
			if _, removeErr := s.store.UnregisterFCMToken(ctx, token, ""); removeErr != nil {
				s.logger.Error("remove stale FCM token", "error", removeErr)
			}
		}
	}
	return result, nil
}

// handlePushTest serves POST /api/notifications/push/test.
func (s *server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	if !pushConfigured() {
		detail := "Push notifications are not configured"
		if configErr := pushConfigurationError(); configErr != nil && *configErr != "" {
			detail = *configErr
		}
		writeError(w, http.StatusBadRequest, detail)
		return
	}

	// Scope the test to the caller resolved by the auth gate. listFCMTokensFromDB
	// already treats an empty email as "every registered token", which is the
	// only sensible target when the identity is unknown (auth mode off, or a
	// forward request from an untrusted peer).
	email := pushCaller(r).Email
	tokens, err := pushListTokens(r.Context(), pushDatabasePath(), email)
	if err != nil {
		s.logger.Error("list push tokens", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	if len(tokens) == 0 {
		writeError(w, http.StatusBadRequest, "No browser is registered for push notifications yet")
		return
	}

	result, err := s.sendFCMPush(r.Context(), email, tokens)
	if err != nil {
		s.logger.Error("send FCM test notification", "path", r.URL.Path, "error", err)
		writeError(w, http.StatusBadGateway, "Firebase rejected the test notification")
		return
	}
	if result.Failed > 0 && result.Sent == 0 {
		writeError(w, http.StatusBadGateway, "Firebase rejected the test notification")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"sent":    result.Sent,
		"failed":  result.Failed,
		"skipped": false,
	})
}
