package api_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/martynvdijke/listsync/backend/internal/api"
)

func forwardOptions(trusted ...string) api.Options {
	if len(trusted) == 0 {
		trusted = []string{"10.0.0.0/8"}
	}
	return api.Options{AuthMode: "forward", TrustedProxies: trusted}
}

func authRequest(t *testing.T, handler http.Handler, method, path, body string, remoteAddr string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, path, reader)
	request.RemoteAddr = remoteAddr
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

func TestAuthForwardTrustedPeerAllowed(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "User@Example.Test",
		"remote-name":  "  Example User ",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestAuthForwardUntrustedPeerHeaderIgnored(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", map[string]string{
		"remote-email":    "user@example.test",
		"x-listsync-user": "forged@example.test",
	})
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	if body["detail"] != "Authentication required" {
		t.Errorf("detail = %#v", body["detail"])
	}
}

func TestAuthForwardDisallowedEmail(t *testing.T) {
	t.Setenv("OIDC_ALLOWED_EMAILS", "other@example.test, third@example.test")
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/lists", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
	})
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if body := decode(t, recorder); body["detail"] != "Email not allowed" {
		t.Errorf("detail = %#v", body["detail"])
	}
}

func TestAuthForwardNavigationRedirects(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/dashboard?tab=1", "", "192.0.2.10:5555", map[string]string{
		"Accept": "text/html,application/xhtml+xml",
	})
	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Location"); got != "/login?redirect=%2Fdashboard%3Ftab%3D1" {
		t.Errorf("location = %q", got)
	}
}

func TestAuthForwardPublicPathsAllowed(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	for _, path := range []string{
		"/healthz",
		"/api/config/public",
		"/api/system/health",
		"/api/auth/session",
		"/firebase-messaging-sw.js",
		"/favicon.ico",
		"/robots.txt",
	} {
		recorder := authRequest(t, handler, http.MethodGet, path, "", "192.0.2.10:5555", nil)
		if recorder.Code == http.StatusUnauthorized || recorder.Code == http.StatusForbidden || recorder.Code == http.StatusFound {
			t.Errorf("%s was gated: %d %s", path, recorder.Code, recorder.Header().Get("Location"))
		}
	}
}

func TestAuthHeaderHygieneUsesTrustedIdentity(t *testing.T) {
	fake := &fakeStore{}
	handler := newHandler(t, fake, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/notifications/push/status", "", "10.1.2.3:5555", map[string]string{
		"remote-email":          "real@example.test",
		"remote-name":           "Real Name",
		"x-listsync-user":       "forged@example.test",
		"x-listsync-user-name":  "Forged Name",
		"x-listsync-user-agent": "ForgedAgent",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if fake.lastFCMCountEmail != "real@example.test" {
		t.Errorf("handler saw identity %q, want the resolved peer identity", fake.lastFCMCountEmail)
	}
}

func TestAuthLegacyProxyNeverReceivesIdentityHeaders(t *testing.T) {
	var got http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	options := forwardOptions()
	options.LegacyAPIURL = upstream.URL
	handler := newHandler(t, &fakeStore{}, options)
	recorder := authRequest(t, handler, http.MethodGet, "/api/legacy", "", "10.1.2.3:5555", map[string]string{
		"remote-email":         "real@example.test",
		"remote-name":          "Real Name",
		"x-listsync-user":      "forged@example.test",
		"x-listsync-user-name": "Forged Name",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	for _, header := range []string{"x-listsync-user", "x-listsync-user-name", "x-listsync-user-agent"} {
		if value := got.Get(header); value != "" {
			t.Errorf("%s reached legacy with %q", header, value)
		}
	}
}

func TestAuthIdentityHeadersStrippedInOffMode(t *testing.T) {
	var got http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	handler := newHandler(t, &fakeStore{}, api.Options{LegacyAPIURL: upstream.URL})
	recorder := authRequest(t, handler, http.MethodGet, "/api/legacy", "", "192.0.2.10:5555", map[string]string{
		"x-listsync-user":       "forged@example.test",
		"x-listsync-user-name":  "Forged Name",
		"x-listsync-user-agent": "ForgedAgent",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	for _, header := range []string{"x-listsync-user", "x-listsync-user-name", "x-listsync-user-agent"} {
		if value := got.Get(header); value != "" {
			t.Errorf("%s reached legacy with %q in off mode", header, value)
		}
	}
}

func TestAuthSessionOffMode(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, api.Options{})
	recorder := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	body := decode(t, recorder)
	assertKeys(t, body, "authenticated", "oidc_enabled", "email", "name", "source", "reason")
	if body["authenticated"] != true || body["oidc_enabled"] != false || body["source"] != "disabled" {
		t.Errorf("off session = %#v", body)
	}
	if body["email"] != nil || body["name"] != nil || body["reason"] != nil {
		t.Errorf("off identity = %#v", body)
	}
}

func TestAuthSessionForwardModes(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	recorder := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "User@Example.Test",
		"remote-name":  "Example User",
	})
	body := decode(t, recorder)
	if body["authenticated"] != true || body["source"] != "forward-auth" || body["email"] != "user@example.test" || body["name"] != "Example User" || body["reason"] != nil {
		t.Errorf("forward session = %#v", body)
	}

	anonymous := authRequest(t, handler, http.MethodGet, "/api/auth/session", "", "192.0.2.10:5555", nil)
	body = decode(t, anonymous)
	if body["authenticated"] != false || body["reason"] != "unauthenticated" || body["email"] != nil || body["source"] != nil {
		t.Errorf("anonymous session = %#v", body)
	}

	t.Setenv("OIDC_ALLOWED_EMAILS", "other@example.test")
	disallowedHandler := newHandler(t, &fakeStore{}, forwardOptions())
	disallowed := authRequest(t, disallowedHandler, http.MethodGet, "/api/auth/session", "", "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
	})
	body = decode(t, disallowed)
	if body["authenticated"] != false || body["reason"] != "not_allowed" || body["email"] != nil {
		t.Errorf("disallowed session = %#v", body)
	}
}

func TestAuthLogoutIsPublicAndReportsForwardAuth(t *testing.T) {
	off := newHandler(t, &fakeStore{}, api.Options{})
	recorder := authRequest(t, off, http.MethodPost, "/auth/logout", "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("off status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body := decode(t, recorder)
	assertKeys(t, body, "success", "forward_auth")
	if body["success"] != true || body["forward_auth"] != false {
		t.Errorf("off logout = %#v", body)
	}

	// An untrusted peer must still reach the public route in forward mode.
	forward := newHandler(t, &fakeStore{}, forwardOptions())
	recorder = authRequest(t, forward, http.MethodPost, "/auth/logout", "", "192.0.2.10:5555", nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("forward status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	body = decode(t, recorder)
	if body["success"] != true || body["forward_auth"] != true {
		t.Errorf("forward logout = %#v", body)
	}
}

func TestAuthTokenStillAcceptedForNonBrowserCallers(t *testing.T) {
	options := forwardOptions()
	options.APIToken = "secret"
	handler := newHandler(t, &fakeStore{}, options)

	unauthorised := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", nil)
	if unauthorised.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", unauthorised.Code)
	}
	authorised := authRequest(t, handler, http.MethodGet, "/api/lists", "", "192.0.2.10:5555", map[string]string{
		"Authorization": "Bearer secret",
	})
	if authorised.Code != http.StatusOK {
		t.Fatalf("token status = %d, body = %s", authorised.Code, authorised.Body.String())
	}
}

func TestAuthCSRFProtection(t *testing.T) {
	handler := newHandler(t, &fakeStore{}, forwardOptions())
	body := `{"list_type":"imdb","list_id":"ur1","user_id":"1"}`

	cross := authRequest(t, handler, http.MethodPost, "http://listsync.test/api/lists", body, "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
		"Origin":       "https://evil.test",
	})
	if cross.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, body = %s", cross.Code, cross.Body.String())
	}
	if detail := decode(t, cross)["detail"]; detail != "Cross-origin request rejected" {
		t.Errorf("cross-origin detail = %#v", detail)
	}

	same := authRequest(t, handler, http.MethodPost, "http://listsync.test/api/lists", body, "10.1.2.3:5555", map[string]string{
		"remote-email": "user@example.test",
		"Origin":       "http://listsync.test",
	})
	if same.Code != http.StatusOK {
		t.Fatalf("same-origin status = %d, body = %s", same.Code, same.Body.String())
	}
}

func TestNewRejectsForwardWithoutProxies(t *testing.T) {
	if _, err := api.New(&fakeStore{}, api.Options{AuthMode: "forward"}); err == nil {
		t.Fatal("api.New accepted forward mode without trusted proxies")
	}
	if _, err := api.New(&fakeStore{}, api.Options{AuthMode: "forward", TrustedProxies: []string{"0.0.0.0/0"}}); err == nil {
		t.Fatal("api.New accepted a catch-all trusted proxy")
	}
}
