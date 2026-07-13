package config

import "testing"

const validToken = "0123456789abcdef0123456789abcdef"

func setValidEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("ADMIN_TOKEN", validToken)
	t.Setenv("LISTEN_ADDR", "")
	t.Setenv("BASE_URL", "")
	t.Setenv("DATABASE_PATH", "")
	t.Setenv("TRUST_PROXY_HEADERS", "")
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
