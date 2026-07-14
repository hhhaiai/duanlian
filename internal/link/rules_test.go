package link

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestValidateTargetTrimsAndPreservesURL(t *testing.T) {
	got, err := ValidateTarget("  https://example.com/a?q=1#part  ")
	if err != nil {
		t.Fatalf("ValidateTarget() error = %v", err)
	}
	if got != "https://example.com/a?q=1#part" {
		t.Fatalf("ValidateTarget() = %q", got)
	}
}

func TestValidateTargetRejectsInvalidURLs(t *testing.T) {
	tests := []string{
		"",
		"example.com/path",
		"ftp://example.com/file",
		"https:///missing-host",
		"https://user:password@example.com/private",
		"https://example.com/" + strings.Repeat("a", 8193),
	}
	for _, input := range tests {
		t.Run(input, func(t *testing.T) {
			if _, err := ValidateTarget(input); err == nil {
				t.Fatal("ValidateTarget() error = nil")
			}
		})
	}
}

func TestValidatePromotionCode(t *testing.T) {
	got, err := ValidatePromotionCode(" 渠道-42 ")
	if err != nil || got != "渠道-42" {
		t.Fatalf("ValidatePromotionCode() = %q, %v", got, err)
	}
	if _, err := ValidatePromotionCode(strings.Repeat("a", 129)); err == nil {
		t.Fatal("overlong promotion code was accepted")
	}
}

func TestGenerateCodeUsesSevenBase62Characters(t *testing.T) {
	code, err := GenerateCode(bytes.NewReader([]byte{0, 1, 2, 3, 4, 5, 6}))
	if err != nil {
		t.Fatalf("GenerateCode() error = %v", err)
	}
	if !regexp.MustCompile(`^[0-9A-Za-z]{7}$`).MatchString(code) {
		t.Fatalf("GenerateCode() = %q", code)
	}
}

func TestGenerateCodeRejectsBiasedBytes(t *testing.T) {
	input := []byte{255, 0, 255, 1, 255, 2, 255, 3, 255, 4, 255, 5, 255, 6}
	code, err := GenerateCode(bytes.NewReader(input))
	if err != nil {
		t.Fatalf("GenerateCode() error = %v", err)
	}
	if code != "0123456" {
		t.Fatalf("GenerateCode() = %q", code)
	}
}

func TestGenerateCodeReturnsReaderError(t *testing.T) {
	want := errors.New("random source failed")
	_, err := GenerateCode(errorReader{err: want})
	if !errors.Is(err, want) {
		t.Fatalf("GenerateCode() error = %v", err)
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }
