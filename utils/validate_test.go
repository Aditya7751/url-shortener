package utils

import (
	"strings"
	"testing"
)

func TestValidateURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{"valid https", "https://example.com", false},
		{"valid http", "http://example.com/path?query=1", false},
		{"valid localhost", "http://localhost:3000/app", false},
		{"empty", "", true},
		{"whitespace only", "   ", true},
		{"too long", "https://example.com/" + strings.Repeat("a", MaxURLLength), true},
		{"malformed", "http://[::1", true},
		{"missing scheme", "example.com", true},
		{"ftp scheme", "ftp://example.com", true},
		{"javascript scheme", "javascript:alert(1)", true},
		{"mailto scheme", "mailto:a@example.com", true},
		{"no host", "https://", true},
		{"no host with path", "http:///path", true},
		{"single-label host", "http://notarealhost", true},
		{"single-label host with port", "http://notarealhost:8080", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateURL(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateURL(%q) error = %v, wantErr %v", tt.url, err, tt.wantErr)
			}
		})
	}
}

func TestValidateURL_TrimsWhitespace(t *testing.T) {
	if err := ValidateURL("  https://example.com  "); err != nil {
		t.Errorf("expected whitespace-padded valid URL to pass, got: %v", err)
	}
}

func TestValidateURL_ExactlyMaxLength(t *testing.T) {
	base := "https://example.com/"
	padded := base + strings.Repeat("a", MaxURLLength-len(base))
	if len(padded) != MaxURLLength {
		t.Fatalf("test setup error: constructed URL has length %d, want %d", len(padded), MaxURLLength)
	}
	if err := ValidateURL(padded); err != nil {
		t.Errorf("URL at exactly MaxURLLength (%d) should be valid, got: %v", MaxURLLength, err)
	}
	if err := ValidateURL(padded + "a"); err == nil {
		t.Errorf("URL one character over MaxURLLength should be rejected")
	}
}

func TestValidateAlias(t *testing.T) {
	tests := []struct {
		name    string
		alias   string
		wantErr bool
	}{
		{"valid alphanumeric", "myLink123", false},
		{"single char", "a", false},
		{"max length", strings.Repeat("a", MaxAliasLength), false},
		{"too long", strings.Repeat("a", MaxAliasLength+1), true},
		{"empty", "", true},
		{"contains space", "my link", true},
		{"contains hyphen", "my-link", true},
		{"contains underscore", "my_link", true},
		{"reserved: shorten", "shorten", true},
		{"reserved: urls", "urls", true},
		{"reserved: health", "health", true},
		{"reserved case-insensitive", "URLS", true},
		{"reserved mixed case", "Health", true},
		{"not reserved substring", "myurls", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAlias(tt.alias)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateAlias(%q) error = %v, wantErr %v", tt.alias, err, tt.wantErr)
			}
		})
	}
}
