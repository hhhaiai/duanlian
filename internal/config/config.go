package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const minimumTokenLength = 32

type Config struct {
	ListenAddr        string
	BaseURL           string
	DatabasePath      string
	AdminToken        string
	TrustProxyHeaders bool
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

	parsedBaseURL, err := url.Parse(cfg.BaseURL)
	if err != nil || (parsedBaseURL.Scheme != "http" && parsedBaseURL.Scheme != "https") || parsedBaseURL.Hostname() == "" || parsedBaseURL.User != nil {
		return Config{}, fmt.Errorf("BASE_URL must be an absolute HTTP or HTTPS URL without user information")
	}
	if (parsedBaseURL.Path != "" && parsedBaseURL.Path != "/") || parsedBaseURL.RawQuery != "" || parsedBaseURL.Fragment != "" {
		return Config{}, fmt.Errorf("BASE_URL must not include a path, query, or fragment")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")

	if raw := os.Getenv("TRUST_PROXY_HEADERS"); raw != "" {
		cfg.TrustProxyHeaders, err = strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("TRUST_PROXY_HEADERS: %w", err)
		}
	}

	return cfg, nil
}

func valueOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
