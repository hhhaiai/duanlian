package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"shortlink/internal/config"
	"shortlink/internal/link"
	"shortlink/internal/store"
)

const maximumRequestBody = 16 * 1024

//go:embed admin.html
var adminFiles embed.FS

type server struct {
	config config.Config
	store  *store.SQLite
	random io.Reader
	logger *slog.Logger
}

func New(cfg config.Config, database *store.SQLite, random io.Reader, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	s := &server{config: cfg, store: database, random: random, logger: logger}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin", s.handleAdmin)
	mux.HandleFunc("POST /api/v1/links", s.handleCreateLink)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /{code}", s.handleRedirect)
	return s.logRequests(mux)
}

func (s *server) handleAdmin(w http.ResponseWriter, _ *http.Request) {
	page, err := adminFiles.ReadFile("admin.html")
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page)
}

func (s *server) handleCreateLink(w http.ResponseWriter, r *http.Request) {
	if !s.authenticated(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		s.writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maximumRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request struct {
		URL string `json:"url"`
	}
	if err := decoder.Decode(&request); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
			return
		}
		s.writeError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if err := ensureJSONEnded(decoder); err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}

	target, err := link.ValidateTarget(request.URL)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	createdLink, created, err := s.store.CreateOrGet(r.Context(), target, s.random)
	if err != nil {
		s.logger.Error("create short link", "error", err)
		s.writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	s.writeJSON(w, status, struct {
		Code      string `json:"code"`
		TargetURL string `json:"target_url"`
		ShortURL  string `json:"short_url"`
		CreatedAt string `json:"created_at"`
	}{
		Code:      createdLink.Code,
		TargetURL: createdLink.TargetURL,
		ShortURL:  s.config.BaseURL + "/" + createdLink.Code,
		CreatedAt: createdLink.CreatedAt.Format(time.RFC3339Nano),
	})
}

func ensureJSONEnded(decoder *json.Decoder) error {
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return errors.New("multiple JSON values")
	}
	return err
}

func (s *server) handleRedirect(w http.ResponseWriter, r *http.Request) {
	result, err := s.store.GetByCode(r.Context(), r.PathValue("code"))
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.logger.Error("resolve short link", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, result.TargetURL, http.StatusFound)
}

func (s *server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) handleReady(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		s.logger.Error("database readiness check", "error", err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *server) authenticated(r *http.Request) bool {
	const prefix = "Bearer "
	value := r.Header.Get("Authorization")
	if !strings.HasPrefix(value, prefix) {
		return false
	}
	supplied := sha256.Sum256([]byte(strings.TrimPrefix(value, prefix)))
	expected := sha256.Sum256([]byte(s.config.AdminToken))
	return subtle.ConstantTimeCompare(supplied[:], expected[:]) == 1
}

func (s *server) writeError(w http.ResponseWriter, status int, message string) {
	s.writeJSON(w, status, map[string]string{"error": message})
}

func (s *server) writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		s.logger.Error("write JSON response", "error", err)
	}
}

type responseStatusWriter struct {
	http.ResponseWriter
	status int
}

func (w *responseStatusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseStatusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (s *server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		writer := &responseStatusWriter{ResponseWriter: w}
		next.ServeHTTP(writer, r)
		status := writer.status
		if status == 0 {
			status = http.StatusOK
		}
		s.logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(started).Milliseconds(),
			"client_ip", s.clientIP(r),
		)
	})
}

func (s *server) clientIP(r *http.Request) string {
	if s.config.TrustProxyHeaders {
		if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]); forwarded != "" {
			return forwarded
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
