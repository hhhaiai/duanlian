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
		BaseURL:      "https://s.example.com",
		AdminToken:   testToken,
		DatabasePath: filepath.Join(t.TempDir(), "unused.db"),
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	return testServer{handler: New(cfg, db, rand.Reader, logger), db: db, cfg: cfg}
}

func performRequest(handler http.Handler, method, path, body string, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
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
