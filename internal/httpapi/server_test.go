package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"shortlink/internal/config"
	"shortlink/internal/store"
)

const testToken = "0123456789abcdef0123456789abcdef"

type testServer struct {
	handler http.Handler
	db      *store.SQLite
	cfg     config.Config
}

func newTestServer(t *testing.T) testServer {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "links.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	cfg := config.Config{
		BaseURL:              "https://s.example.com",
		PublicBaseURLs:       []string{"https://s.example.com", "https://go.example.com"},
		AdminToken:           testToken,
		PromotionKey:         []byte("0123456789abcdef0123456789abcdef"),
		PromotionVerifyToken: "abcdef0123456789abcdef0123456789",
		DatabasePath:         filepath.Join(t.TempDir(), "unused.db"),
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return testServer{handler: New(cfg, db, rand.Reader, logger), db: db, cfg: cfg}
}

func performRequest(handler http.Handler, method, path, body string, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "https://s.example.com"+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

func performRequestAt(handler http.Handler, method, requestURL, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, requestURL, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

type linkResponse struct {
	Code      string `json:"code"`
	TargetURL string `json:"target_url"`
	ShortURL  string `json:"short_url"`
	CreatedAt string `json:"created_at"`
}

func decodeLinkResponse(t *testing.T, recorder *httptest.ResponseRecorder) linkResponse {
	t.Helper()
	var response linkResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response %q: %v", recorder.Body.String(), err)
	}
	return response
}

func TestCreateLinkRequiresAuthentication(t *testing.T) {
	server := newTestServer(t)
	body := `{"url":"https://example.com/a"}`

	for _, token := range []string{"", "wrong-token"} {
		recorder := performRequest(server.handler, http.MethodPost, "/api/v1/links", body, token)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
		}
		if recorder.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Fatalf("WWW-Authenticate = %q", recorder.Header().Get("WWW-Authenticate"))
		}
	}
}

func TestCreateLinkAndReturnExistingLink(t *testing.T) {
	server := newTestServer(t)
	body := `{"url":"https://example.com/a?q=1"}`

	firstRecorder := performRequest(server.handler, http.MethodPost, "/api/v1/links", body, testToken)
	if firstRecorder.Code != http.StatusCreated {
		t.Fatalf("first status = %d, body = %s", firstRecorder.Code, firstRecorder.Body.String())
	}
	if got := firstRecorder.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := firstRecorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	first := decodeLinkResponse(t, firstRecorder)
	if first.TargetURL != "https://example.com/a?q=1" || first.Code == "" || first.CreatedAt == "" {
		t.Fatalf("first response = %+v", first)
	}
	if first.ShortURL != "https://s.example.com/"+first.Code {
		t.Fatalf("short URL = %q", first.ShortURL)
	}

	secondRecorder := performRequest(server.handler, http.MethodPost, "/api/v1/links", body, testToken)
	if secondRecorder.Code != http.StatusOK {
		t.Fatalf("second status = %d, body = %s", secondRecorder.Code, secondRecorder.Body.String())
	}
	second := decodeLinkResponse(t, secondRecorder)
	if second != first {
		t.Fatalf("second response = %+v, want %+v", second, first)
	}
}

func TestCreateLinkRejectsInvalidBodies(t *testing.T) {
	server := newTestServer(t)
	tests := []struct {
		name   string
		body   string
		status int
	}{
		{name: "malformed", body: `{`, status: http.StatusBadRequest},
		{name: "trailing JSON", body: `{"url":"https://example.com"}{}`, status: http.StatusBadRequest},
		{name: "unknown field", body: `{"url":"https://example.com","extra":true}`, status: http.StatusBadRequest},
		{name: "invalid URL", body: `{"url":"javascript:alert(1)"}`, status: http.StatusBadRequest},
		{name: "too large", body: `{"url":"https://example.com/` + strings.Repeat("a", 17*1024) + `"}`, status: http.StatusRequestEntityTooLarge},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := performRequest(server.handler, http.MethodPost, "/api/v1/links", test.body, testToken)
			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, test.status, recorder.Body.String())
			}
			if !strings.Contains(recorder.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("Content-Type = %q", recorder.Header().Get("Content-Type"))
			}
		})
	}
}

func TestRedirectReturnsLocationWithoutCaching(t *testing.T) {
	server := newTestServer(t)
	created := performRequest(server.handler, http.MethodPost, "/api/v1/links", `{"url":"https://example.com/destination"}`, testToken)
	link := decodeLinkResponse(t, created)

	recorder := performRequest(server.handler, http.MethodGet, "/"+link.Code, "", "")
	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Location"); got != link.TargetURL {
		t.Fatalf("Location = %q", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
}

func TestPromotionLinkIsDomainBoundAndVerifiable(t *testing.T) {
	server := newTestServer(t)
	body := `{"url":"https://app.example.com/register?source=short","domain":"go.example.com","promotion_code":"channel-42"}`

	created := performRequest(server.handler, http.MethodPost, "/api/v1/links", body, testToken)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", created.Code, created.Body.String())
	}
	link := decodeLinkResponse(t, created)
	if link.ShortURL != "https://go.example.com/"+link.Code {
		t.Fatalf("short URL = %q", link.ShortURL)
	}

	wrongDomain := performRequest(server.handler, http.MethodGet, "/"+link.Code, "", "")
	if wrongDomain.Code != http.StatusNotFound {
		t.Fatalf("wrong-domain status = %d", wrongDomain.Code)
	}

	redirect := performRequestAt(server.handler, http.MethodGet, link.ShortURL, "", "")
	if redirect.Code != http.StatusFound {
		t.Fatalf("redirect status = %d, body = %s", redirect.Code, redirect.Body.String())
	}
	location, err := url.Parse(redirect.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	promotionToken := location.Query().Get("promotion_token")
	if promotionToken == "" || strings.Contains(redirect.Header().Get("Location"), "channel-42") {
		t.Fatalf("promotion redirect is not opaque: %q", redirect.Header().Get("Location"))
	}

	verifyBody := `{"token":"` + promotionToken + `","target_url":"https://app.example.com/register?source=short"}`
	verified := performRequest(server.handler, http.MethodPost, "/api/v1/promotions/verify", verifyBody, "abcdef0123456789abcdef0123456789")
	if verified.Code != http.StatusOK || !strings.Contains(verified.Body.String(), `"promotion_code":"channel-42"`) {
		t.Fatalf("verify status/body = %d %s", verified.Code, verified.Body.String())
	}
	if verified.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("verify Cache-Control = %q", verified.Header().Get("Cache-Control"))
	}

	position := len(promotionToken) / 2
	replacement := "A"
	if promotionToken[position] == 'A' {
		replacement = "B"
	}
	tampered := promotionToken[:position] + replacement + promotionToken[position+1:]
	tamperedBody := `{"token":"` + tampered + `","target_url":"https://app.example.com/register?source=short"}`
	rejected := performRequest(server.handler, http.MethodPost, "/api/v1/promotions/verify", tamperedBody, "abcdef0123456789abcdef0123456789")
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("tampered verify status = %d, body = %s", rejected.Code, rejected.Body.String())
	}
}

func TestPromotionRedirectPreservesRawTargetQuery(t *testing.T) {
	server := newTestServer(t)
	target := "https://app.example.com/register?b=2&a=1;b=3&dup=x&dup=y&space=a%20b#finish"
	body := `{"url":"` + target + `","promotion_code":"channel-raw"}`
	created := performRequest(server.handler, http.MethodPost, "/api/v1/links", body, testToken)
	if created.Code != http.StatusCreated {
		t.Fatalf("create status/body = %d %s", created.Code, created.Body.String())
	}
	link := decodeLinkResponse(t, created)
	redirect := performRequest(server.handler, http.MethodGet, "/"+link.Code, "", "")
	location := redirect.Header().Get("Location")
	wantPrefix := "https://app.example.com/register?b=2&a=1;b=3&dup=x&dup=y&space=a%20b&promotion_token="
	if redirect.Code != http.StatusFound || !strings.HasPrefix(location, wantPrefix) || !strings.HasSuffix(location, "#finish") {
		t.Fatalf("redirect status/location = %d %q", redirect.Code, location)
	}
}

func TestCreatePromotionLinkRejectsReservedTargetParameter(t *testing.T) {
	server := newTestServer(t)
	for _, target := range []string{
		"https://app.example.com/register?promotion_token=forged",
		"https://app.example.com/register?a=1;promotion_token=forged",
		"https://app.example.com/register?%70romotion_token=forged",
	} {
		body := `{"url":"` + target + `","promotion_code":"channel-42"}`
		recorder := performRequest(server.handler, http.MethodPost, "/api/v1/links", body, testToken)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("target %q status/body = %d %s", target, recorder.Code, recorder.Body.String())
		}
	}
}

func TestPromotionRedirectFailsClosedWithoutEncryptionKey(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "links.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	created, _, err := db.CreateOrGetRoute(context.Background(), "https://app.example.com/register", "https://s.example.com", "channel-42", rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BaseURL: "https://s.example.com", AdminToken: testToken}
	handler := New(cfg, db, rand.Reader, slog.New(slog.NewJSONHandler(io.Discard, nil)))

	recorder := performRequest(handler, http.MethodGet, "/"+created.Code, "", "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestCanonicalHostRemovesDefaultPorts(t *testing.T) {
	tests := map[string]string{
		"S.Example.COM:443": "s.example.com",
		"s.example.com:80":  "s.example.com",
		"[::1]:443":         "[::1]",
		"[::1]:8080":        "[::1]:8080",
	}
	for input, want := range tests {
		if got := canonicalHost(input); got != want {
			t.Fatalf("canonicalHost(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestUnknownShortCodeReturnsNotFound(t *testing.T) {
	server := newTestServer(t)
	recorder := performRequest(server.handler, http.MethodGet, "/missing", "", "")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d", recorder.Code)
	}
}

func TestAdminAndHealthEndpoints(t *testing.T) {
	server := newTestServer(t)

	admin := performRequest(server.handler, http.MethodGet, "/admin", "", "")
	if admin.Code != http.StatusOK || !strings.Contains(admin.Body.String(), "生成短链接") {
		t.Fatalf("admin status/body = %d %q", admin.Code, admin.Body.String())
	}
	if !strings.Contains(admin.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("admin Content-Type = %q", admin.Header().Get("Content-Type"))
	}
	if !strings.Contains(admin.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("admin Content-Security-Policy = %q", admin.Header().Get("Content-Security-Policy"))
	}
	if admin.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("admin X-Frame-Options = %q", admin.Header().Get("X-Frame-Options"))
	}

	for _, path := range []string{"/healthz", "/readyz"} {
		recorder := performRequest(server.handler, http.MethodGet, path, "", "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestReadyReturnsUnavailableAfterDatabaseCloses(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "links.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{BaseURL: "https://s.example.com", AdminToken: testToken}
	handler := New(cfg, db, rand.Reader, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	recorder := performRequest(handler, http.MethodGet, "/readyz", "", "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}

func TestKnownRoutesRejectWrongMethods(t *testing.T) {
	server := newTestServer(t)
	tests := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/links"},
		{http.MethodPost, "/healthz"},
		{http.MethodPost, "/readyz"},
		{http.MethodPost, "/admin"},
	}
	for _, test := range tests {
		recorder := performRequest(server.handler, test.method, test.path, "", "")
		if recorder.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s status = %d", test.method, test.path, recorder.Code)
		}
	}
}

func TestHandlerDoesNotWriteAuthorizationToLogs(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "links.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var logs bytes.Buffer
	cfg := config.Config{BaseURL: "https://s.example.com", AdminToken: testToken}
	handler := New(cfg, db, rand.Reader, slog.New(slog.NewJSONHandler(&logs, nil)))

	performRequest(handler, http.MethodPost, "/api/v1/links", `{"url":"https://example.com"}`, testToken)
	if strings.Contains(logs.String(), testToken) || strings.Contains(logs.String(), "Authorization") {
		t.Fatalf("sensitive log content: %s", logs.String())
	}
}

func TestCreateLinkHonorsCancelledContext(t *testing.T) {
	server := newTestServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(`{"url":"https://example.com"}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+testToken)
	recorder := httptest.NewRecorder()
	server.handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
}
