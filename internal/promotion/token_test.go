package promotion

import (
	"strings"
	"testing"
)

func TestTokenIsOpaqueAndTamperEvident(t *testing.T) {
	codec, err := New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	claim := Claim{LinkCode: "abc1234", PromotionCode: "hidden-campaign"}
	token, err := codec.Seal(claim)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(token, claim.PromotionCode) {
		t.Fatalf("token exposes promotion code: %q", token)
	}
	if len(token) > 256 {
		t.Fatalf("token is unexpectedly large: %d bytes", len(token))
	}
	got, err := codec.Open(token)
	if err != nil || got != claim {
		t.Fatalf("Open() = %+v, %v", got, err)
	}

	position := len(token) / 2
	last := token[position]
	replacement := byte('A')
	if last == replacement {
		replacement = 'B'
	}
	if _, err := codec.Open(token[:position] + string(replacement) + token[position+1:]); err == nil {
		t.Fatal("tampered token was accepted")
	}
}
