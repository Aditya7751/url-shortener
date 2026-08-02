package utils

import (
	"strings"
	"testing"
)

func TestGenerateShortCode_Length(t *testing.T) {
	for _, length := range []int{1, 6, 7, 32} {
		code, err := GenerateShortCode(length)
		if err != nil {
			t.Fatalf("GenerateShortCode(%d) unexpected error: %v", length, err)
		}
		if len(code) != length {
			t.Errorf("GenerateShortCode(%d) returned length %d: %q", length, len(code), code)
		}
	}
}

func TestGenerateShortCode_AlphabetOnly(t *testing.T) {
	code, err := GenerateShortCode(64)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, r := range code {
		if !strings.ContainsRune(Alphabet, r) {
			t.Errorf("code contains character %q not in Alphabet: %q", r, code)
		}
	}
}

func TestGenerateShortCode_NonPositiveLength(t *testing.T) {
	for _, length := range []int{0, -1, -100} {
		if _, err := GenerateShortCode(length); err == nil {
			t.Errorf("GenerateShortCode(%d) expected an error, got nil", length)
		}
	}
}

func TestGenerateShortCode_Randomness(t *testing.T) {
	seen := make(map[string]bool)
	const n = 1000
	for i := 0; i < n; i++ {
		code, err := GenerateShortCode(DefaultCodeLength)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if seen[code] {
			t.Fatalf("generated duplicate code %q within %d attempts at length %d", code, n, DefaultCodeLength)
		}
		seen[code] = true
	}
}
