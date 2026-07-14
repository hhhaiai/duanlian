package link

import (
	"fmt"
	"io"
	"net/url"
	"strings"
)

const (
	alphabet                  = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	codeLength                = 7
	maximumURLBytes           = 8192
	maximumPromotionCodeBytes = 128
)

const PromotionTokenParameter = "promotion_token"

func ValidatePromotionCode(input string) (string, error) {
	code := strings.TrimSpace(input)
	if len([]byte(code)) > maximumPromotionCodeBytes {
		return "", fmt.Errorf("promotion code exceeds %d bytes", maximumPromotionCodeBytes)
	}
	return code, nil
}

func ValidateTarget(input string) (string, error) {
	target := strings.TrimSpace(input)
	if target == "" {
		return "", fmt.Errorf("URL is required")
	}
	if len([]byte(target)) > maximumURLBytes {
		return "", fmt.Errorf("URL exceeds %d bytes", maximumURLBytes)
	}

	parsed, err := url.Parse(target)
	if err != nil {
		return "", fmt.Errorf("parse URL: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("URL scheme must be http or https")
	}
	if parsed.Hostname() == "" {
		return "", fmt.Errorf("URL must include a hostname")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("URL must not include user information")
	}
	if !validPercentEncoding(parsed.RawQuery) {
		return "", fmt.Errorf("URL query contains invalid percent encoding")
	}
	reserved, err := hasQueryParameter(parsed.RawQuery, PromotionTokenParameter)
	if err != nil {
		return "", fmt.Errorf("parse URL query: %w", err)
	}
	if reserved {
		return "", fmt.Errorf("URL must not include reserved query parameter %q", PromotionTokenParameter)
	}

	return target, nil
}

func hasQueryParameter(rawQuery, name string) (bool, error) {
	for _, field := range strings.FieldsFunc(rawQuery, func(character rune) bool { return character == '&' || character == ';' }) {
		key, _, _ := strings.Cut(field, "=")
		decoded, err := url.QueryUnescape(key)
		if err != nil {
			return false, err
		}
		if decoded == name {
			return true, nil
		}
	}
	return false, nil
}

func validPercentEncoding(value string) bool {
	for index := 0; index < len(value); index++ {
		if value[index] != '%' {
			continue
		}
		if index+2 >= len(value) || !isHex(value[index+1]) || !isHex(value[index+2]) {
			return false
		}
		index += 2
	}
	return true
}

func isHex(value byte) bool {
	return (value >= '0' && value <= '9') || (value >= 'a' && value <= 'f') || (value >= 'A' && value <= 'F')
}

func GenerateCode(random io.Reader) (string, error) {
	code := make([]byte, codeLength)
	one := []byte{0}
	limit := 256 - (256 % len(alphabet))
	for i := range code {
		for {
			if _, err := io.ReadFull(random, one); err != nil {
				return "", fmt.Errorf("read random byte: %w", err)
			}
			if int(one[0]) >= limit {
				continue
			}
			code[i] = alphabet[int(one[0])%len(alphabet)]
			break
		}
	}
	return string(code), nil
}
