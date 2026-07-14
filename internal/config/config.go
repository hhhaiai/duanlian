package config

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const minimumTokenLength = 32

type Config struct {
	ListenAddr           string
	BaseURL              string
	PublicBaseURLs       []string
	DatabasePath         string
	AdminToken           string
	PromotionKey         []byte
	PromotionVerifyToken string
	TrustProxyHeaders    bool
}

func Load() (Config, error) {
	cfg := Config{
		ListenAddr:   valueOrDefault("LISTEN_ADDR", ":8080"),
		BaseURL:      valueOrDefault("BASE_URL", "http://localhost:8080"),
		DatabasePath: valueOrDefault("DATABASE_PATH", "./data/shortlink.db"),
		AdminToken:   os.Getenv("ADMIN_TOKEN"),
	}

	if len(cfg.AdminToken) < minimumTokenLength {
		return Config{}, fmt.Errorf("ADMIN_TOKEN must contain at least %d characters", minimumTokenLength)
	}

	baseURL, err := validateBaseURL(cfg.BaseURL, "BASE_URL")
	if err != nil {
		return Config{}, err
	}
	cfg.BaseURL = baseURL
	cfg.PublicBaseURLs = []string{baseURL}
	if raw := os.Getenv("PUBLIC_BASE_URLS"); raw != "" {
		cfg.PublicBaseURLs = nil
		seen := make(map[string]struct{})
		seenHosts := make(map[string]string)
		for _, value := range strings.Split(raw, ",") {
			publicBaseURL, err := validateBaseURL(strings.TrimSpace(value), "PUBLIC_BASE_URLS")
			if err != nil {
				return Config{}, err
			}
			if _, exists := seen[publicBaseURL]; exists {
				continue
			}
			parsed, _ := url.Parse(publicBaseURL)
			routingHost := canonicalRoutingHost(parsed)
			if existing, exists := seenHosts[routingHost]; exists {
				return Config{}, fmt.Errorf("PUBLIC_BASE_URLS contains conflicting URLs for host %s: %s and %s", routingHost, existing, publicBaseURL)
			}
			seen[publicBaseURL] = struct{}{}
			seenHosts[routingHost] = publicBaseURL
			cfg.PublicBaseURLs = append(cfg.PublicBaseURLs, publicBaseURL)
		}
		if _, exists := seen[baseURL]; !exists {
			return Config{}, fmt.Errorf("PUBLIC_BASE_URLS must include BASE_URL")
		}
	}

	if raw := os.Getenv("PROMOTION_KEY"); raw != "" {
		cfg.PromotionKey, err = hex.DecodeString(raw)
		if err != nil || len(cfg.PromotionKey) != 32 {
			return Config{}, fmt.Errorf("PROMOTION_KEY must be exactly 64 hexadecimal characters")
		}
	}
	cfg.PromotionVerifyToken = os.Getenv("PROMOTION_VERIFY_TOKEN")
	if cfg.PromotionVerifyToken != "" && len(cfg.PromotionVerifyToken) < minimumTokenLength {
		return Config{}, fmt.Errorf("PROMOTION_VERIFY_TOKEN must contain at least %d characters", minimumTokenLength)
	}
	if (len(cfg.PromotionKey) == 0) != (cfg.PromotionVerifyToken == "") {
		return Config{}, fmt.Errorf("PROMOTION_KEY and PROMOTION_VERIFY_TOKEN must be configured together")
	}

	if raw := os.Getenv("TRUST_PROXY_HEADERS"); raw != "" {
		cfg.TrustProxyHeaders, err = strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TRUST_PROXY_HEADERS: %w", err)
		}
	}

	return cfg, nil
}

func validateBaseURL(value, name string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil {
		return "", fmt.Errorf("%s must contain absolute HTTP or HTTPS URLs without user information", name)
	}
	if (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%s must not include a path, query, or fragment", name)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	hostname := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if hostname == "" {
		return "", fmt.Errorf("%s must include a valid hostname", name)
	}
	port := parsed.Port()
	if (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		parsed.Host = net.JoinHostPort(hostname, port)
	} else if strings.Contains(hostname, ":") {
		parsed.Host = "[" + hostname + "]"
	} else {
		parsed.Host = hostname
	}
	parsed.Path = ""
	parsed.RawPath = ""
	return parsed.String(), nil
}

func canonicalRoutingHost(parsed *url.URL) string {
	hostname := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	port := parsed.Port()
	if port == "80" || port == "443" {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(hostname, port)
	}
	if strings.Contains(hostname, ":") {
		return "[" + hostname + "]"
	}
	return hostname
}

func valueOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
