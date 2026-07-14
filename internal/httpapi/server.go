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
	"net/url"
	"strings"
	"time"

	"shortlink/internal/config"
	"shortlink/internal/link"
	"shortlink/internal/promotion"
	"shortlink/internal/store"
)

const maximumRequestBody = 16 * 1024

//go:embed admin.html
var adminFiles embed.FS

type server struct {
	config        config.Config
	store         *store.SQLite
	random        io.Reader
	logger        *slog.Logger
	baseURLByHost map[string]string
	promotion     *promotion.Codec
}

func New(cfg config.Config, database *store.SQLite, random io.Reader, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	baseURLs := cfg.PublicBaseURLs
	if len(baseURLs) == 0 {
		baseURLs = []string{cfg.BaseURL}
	}
	baseURLByHost := make(map[string]string, len(baseURLs))
	for _, baseURL := range baseURLs {
		parsed, _ := url.Parse(baseURL)
		baseURLByHost[canonicalHost(parsed.Host)] = baseURL
	}
	var promotionCodec *promotion.Codec
	if len(cfg.PromotionKey) != 0 {
		promotionCodec, _ = promotion.New(cfg.PromotionKey)
	}
	s := &server{config: cfg, store: database, random: random, logger: logger, baseURLByHost: baseURLByHost, promotion: promotionCodec}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin", s.handleAdmin)
	mux.HandleFunc("POST /api/v1/links", s.handleCreateLink)
	mux.HandleFunc("POST /api/v1/promotions/verify", s.handleVerifyPromotion)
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
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(page)
}

func (s *server) handleCreateLink(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.authenticated(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		s.writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maximumRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request struct {
		URL           string `json:"url"`
		Domain        string `json:"domain"`
		PromotionCode string `json:"promotion_code"`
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
	baseURL, ok := s.selectBaseURL(request.Domain)
	if !ok {
		s.writeError(w, http.StatusBadRequest, "domain is not configured")
		return
	}
	promotionCode, err := link.ValidatePromotionCode(request.PromotionCode)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if promotionCode != "" && s.promotion == nil {
		s.writeError(w, http.StatusServiceUnavailable, "promotion feature is not configured")
		return
	}
	createdLink, created, err := s.store.CreateOrGetRoute(r.Context(), target, baseURL, promotionCode, s.random)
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
		Code          string `json:"code"`
		TargetURL     string `json:"target_url"`
		ShortURL      string `json:"short_url"`
		PromotionCode string `json:"promotion_code,omitempty"`
		CreatedAt     string `json:"created_at"`
	}{
		Code:          createdLink.Code,
		TargetURL:     createdLink.TargetURL,
		ShortURL:      createdLink.BaseURL + "/" + createdLink.Code,
		PromotionCode: createdLink.PromotionCode,
		CreatedAt:     createdLink.CreatedAt.Format(time.RFC3339Nano),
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
	requestBaseURL, ok := s.baseURLByHost[canonicalHost(r.Host)]
	if !ok {
		http.NotFound(w, r)
		return
	}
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
	if result.BaseURL != requestBaseURL {
		http.NotFound(w, r)
		return
	}
	target := result.TargetURL
	if result.PromotionCode != "" {
		if s.promotion == nil {
			s.writeError(w, http.StatusServiceUnavailable, "promotion feature is not configured")
			return
		}
		token, err := s.promotion.Seal(promotion.Claim{LinkCode: result.Code, PromotionCode: result.PromotionCode})
		if err != nil {
			s.logger.Error("create promotion token", "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
			return
		}
		target = appendQueryParameter(target, link.PromotionTokenParameter, token)
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

func (s *server) handleVerifyPromotion(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !bearerMatches(r, s.config.PromotionVerifyToken) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		s.writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if s.promotion == nil {
		s.writeError(w, http.StatusServiceUnavailable, "promotion feature is not configured")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maximumRequestBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request struct {
		Token     string `json:"token"`
		TargetURL string `json:"target_url"`
	}
	if err := decoder.Decode(&request); err != nil || ensureJSONEnded(decoder) != nil {
		s.writeError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	claim, err := s.promotion.Open(request.Token)
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "invalid promotion token")
		return
	}
	stored, err := s.store.GetByCode(r.Context(), claim.LinkCode)
	if err != nil || stored.TargetURL != request.TargetURL || stored.PromotionCode != claim.PromotionCode {
		s.writeError(w, http.StatusBadRequest, "invalid promotion token")
		return
	}
	s.writeJSON(w, http.StatusOK, struct {
		LinkCode      string `json:"link_code"`
		PromotionCode string `json:"promotion_code"`
		TargetURL     string `json:"target_url"`
	}{LinkCode: claim.LinkCode, PromotionCode: claim.PromotionCode, TargetURL: stored.TargetURL})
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
	return bearerMatches(r, s.config.AdminToken)
}

func bearerMatches(r *http.Request, expectedToken string) bool {
	const prefix = "Bearer "
	value := r.Header.Get("Authorization")
	if expectedToken == "" || !strings.HasPrefix(value, prefix) {
		return false
	}
	supplied := sha256.Sum256([]byte(strings.TrimPrefix(value, prefix)))
	expected := sha256.Sum256([]byte(expectedToken))
	return subtle.ConstantTimeCompare(supplied[:], expected[:]) == 1
}

func (s *server) selectBaseURL(domain string) (string, bool) {
	if strings.TrimSpace(domain) == "" {
		return s.config.BaseURL, true
	}
	baseURL, ok := s.baseURLByHost[canonicalHost(domain)]
	return baseURL, ok
}

func canonicalHost(host string) string {
	value := strings.ToLower(strings.TrimSpace(host))
	if parsedHost, port, err := net.SplitHostPort(value); err == nil {
		parsedHost = strings.TrimSuffix(parsedHost, ".")
		if port == "80" || port == "443" {
			if strings.Contains(parsedHost, ":") {
				return "[" + parsedHost + "]"
			}
			return parsedHost
		}
		return net.JoinHostPort(parsedHost, port)
	}
	return strings.TrimSuffix(value, ".")
}

func appendQueryParameter(target, name, value string) string {
	fragment := ""
	if index := strings.IndexByte(target, '#'); index >= 0 {
		fragment = target[index:]
		target = target[:index]
	}
	separator := "?"
	if strings.Contains(target, "?") {
		separator = "&"
		if strings.HasSuffix(target, "?") || strings.HasSuffix(target, "&") {
			separator = ""
		}
	}
	return target + separator + name + "=" + value + fragment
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
