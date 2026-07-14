package config

import (
	"strings"
	"testing"
)

const validToken = "0123456789abcdef0123456789abcdef"

func setValidEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("ADMIN_TOKEN", validToken)
	t.Setenv("LISTEN_ADDR", "")
	t.Setenv("BASE_URL", "")
	t.Setenv("DATABASE_PATH", "")
	t.Setenv("TRUST_PROXY_HEADERS", "")
	t.Setenv("PUBLIC_BASE_URLS", "")
	t.Setenv("PROMOTION_KEY", "")
	t.Setenv("PROMOTION_VERIFY_TOKEN", "")
}

func TestLoadUsesDefaults(t *testing.T) {
	setValidEnvironment(t)

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.ListenAddr != ":8080" {
		t.Fatalf("ListenAddr = %q", got.ListenAddr)
	}
	if got.BaseURL != "http://localhost:8080" {
		t.Fatalf("BaseURL = %q", got.BaseURL)
	}
	if got.DatabasePath != "./data/shortlink.db" {
		t.Fatalf("DatabasePath = %q", got.DatabasePath)
	}
	if got.AdminToken != validToken {
		t.Fatal("AdminToken was not loaded")
	}
	if got.TrustProxyHeaders {
		t.Fatal("TrustProxyHeaders defaulted to true")
	}
}

func TestLoadReadsOverrides(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("LISTEN_ADDR", "127.0.0.1:9090")
	t.Setenv("BASE_URL", "https://s.example.com/")
	t.Setenv("DATABASE_PATH", "/data/links.db")
	t.Setenv("TRUST_PROXY_HEADERS", "true")

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.ListenAddr != "127.0.0.1:9090" || got.DatabasePath != "/data/links.db" {
		t.Fatalf("unexpected config: %+v", got)
	}
	if got.BaseURL != "https://s.example.com" {
		t.Fatalf("BaseURL = %q", got.BaseURL)
	}
	if !got.TrustProxyHeaders {
		t.Fatal("TrustProxyHeaders = false")
	}
}

func TestLoadReadsMultiplePublicBaseURLsAndPromotionSecrets(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("BASE_URL", "https://s.example.com")
	t.Setenv("PUBLIC_BASE_URLS", "https://s.example.com, https://go.example.com")
	t.Setenv("PROMOTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	t.Setenv("PROMOTION_VERIFY_TOKEN", "abcdef0123456789abcdef0123456789")

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got.PublicBaseURLs) != 2 || got.PublicBaseURLs[0] != "https://s.example.com" || got.PublicBaseURLs[1] != "https://go.example.com" {
		t.Fatalf("PublicBaseURLs = %#v", got.PublicBaseURLs)
	}
	if len(got.PromotionKey) != 32 {
		t.Fatalf("PromotionKey length = %d", len(got.PromotionKey))
	}
	if got.PromotionVerifyToken != "abcdef0123456789abcdef0123456789" {
		t.Fatal("PromotionVerifyToken was not loaded")
	}
}

func TestLoadCanonicalizesPublicBaseURLs(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("BASE_URL", "HTTPS://S.Example.COM:443/")
	t.Setenv("PUBLIC_BASE_URLS", "HTTPS://S.Example.COM:443/, http://GO.Example.COM:80/")

	got, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.BaseURL != "https://s.example.com" {
		t.Fatalf("BaseURL = %q", got.BaseURL)
	}
	if len(got.PublicBaseURLs) != 2 || got.PublicBaseURLs[1] != "http://go.example.com" {
		t.Fatalf("PublicBaseURLs = %#v", got.PublicBaseURLs)
	}
}

func TestLoadRejectsMultipleSchemesForSameHost(t *testing.T) {
	for _, publicBaseURLs := range []string{
		"https://s.example.com, http://s.example.com",
		"https://s.example.com, http://s.example.com:443",
		"http://s.example.com, https://s.example.com:80",
	} {
		t.Run(publicBaseURLs, func(t *testing.T) {
			setValidEnvironment(t)
			t.Setenv("BASE_URL", "https://s.example.com")
			if strings.HasPrefix(publicBaseURLs, "http://") {
				t.Setenv("BASE_URL", "http://s.example.com")
			}
			t.Setenv("PUBLIC_BASE_URLS", publicBaseURLs)
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil")
			}
		})
	}
}

func TestLoadRejectsInvalidPublicBaseURLOrPromotionSecrets(t *testing.T) {
	tests := []struct {
		name  string
		env   string
		value string
	}{
		{name: "public base URL with path", env: "PUBLIC_BASE_URLS", value: "https://s.example.com/path"},
		{name: "short promotion key", env: "PROMOTION_KEY", value: "abcd"},
		{name: "short verification token", env: "PROMOTION_VERIFY_TOKEN", value: "short"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setValidEnvironment(t)
			t.Setenv(test.env, test.value)
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil")
			}
		})
	}
}

func TestLoadRejectsMissingOrShortToken(t *testing.T) {
	setValidEnvironment(t)
	for _, token := range []string{"", "short"} {
		t.Run(token, func(t *testing.T) {
			t.Setenv("ADMIN_TOKEN", token)
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil")
			}
		})
	}
}

func TestLoadRejectsInvalidBaseURL(t *testing.T) {
	setValidEnvironment(t)
	for _, baseURL := range []string{
		"example.com",
		"ftp://example.com",
		"https:///missing-host",
		"https://user@example.com",
		"https://example.com/path",
		"https://example.com?query=1",
		"https://example.com#fragment",
	} {
		t.Run(baseURL, func(t *testing.T) {
			t.Setenv("BASE_URL", baseURL)
			if _, err := Load(); err == nil {
				t.Fatal("Load() error = nil")
			}
		})
	}
}

func TestLoadRejectsInvalidProxyBoolean(t *testing.T) {
	setValidEnvironment(t)
	t.Setenv("TRUST_PROXY_HEADERS", "sometimes")
	if _, err := Load(); err == nil {
		t.Fatal("Load() error = nil")
	}
}
