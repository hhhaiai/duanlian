package promotion

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
)

type Claim struct {
	LinkCode      string `json:"link_code"`
	PromotionCode string `json:"promotion_code"`
}

type Codec struct {
	aead cipher.AEAD
}

func New(key []byte) (*Codec, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create promotion cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create promotion AEAD: %w", err)
	}
	return &Codec{aead: aead}, nil
}

func (c *Codec) Seal(claim Claim) (string, error) {
	plaintext, err := json.Marshal(claim)
	if err != nil {
		return "", fmt.Errorf("encode promotion claim: %w", err)
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate promotion nonce: %w", err)
	}
	sealed := c.aead.Seal(nonce, nonce, plaintext, nil)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (c *Codec) Open(token string) (Claim, error) {
	sealed, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(sealed) < c.aead.NonceSize() {
		return Claim{}, fmt.Errorf("invalid promotion token")
	}
	nonce, ciphertext := sealed[:c.aead.NonceSize()], sealed[c.aead.NonceSize():]
	plaintext, err := c.aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return Claim{}, fmt.Errorf("invalid promotion token")
	}
	var claim Claim
	if err := json.Unmarshal(plaintext, &claim); err != nil || claim.LinkCode == "" || claim.PromotionCode == "" {
		return Claim{}, fmt.Errorf("invalid promotion token")
	}
	return claim, nil
}
