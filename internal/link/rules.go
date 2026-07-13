package link

import (
	"fmt"
	"io"
	"net/url"
	"strings"
)

const (
	alphabet        = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	codeLength      = 7
	maximumURLBytes = 8192
)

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

	return target, nil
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
