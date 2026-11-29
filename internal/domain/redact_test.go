package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactSecrets(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "clean string",
			input:    "Hello world, task running smoothly.",
			expected: "Hello world, task running smoothly.",
		},
		{
			name:     "google api key",
			input:    "API call with AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz12345678", // secret-scan:allow
			expected: "API call with [REDACTED]",
		},
		{
			name:     "github token",
			input:    "Clone using ghp_123456789012345678901234567890123456", // secret-scan:allow
			expected: "Clone using [REDACTED]",
		},
		{
			name:     "url credentials",
			input:    "Connecting to https://user:supersecretpass@example.com/api",
			expected: "Connecting to https://user:[REDACTED]@example.com/api",
		},
		{
			name:     "url query token",
			input:    "GET https://api.service.com/data?token=mysecrettoken12345&other=1",
			expected: "GET https://api.service.com/data?token=[REDACTED]&other=1",
		},
		{
			name:     "generic 32 char token",
			input:    "Auth header Bearer a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4",
			expected: "Auth header Bearer [REDACTED]",
		},
		{
			name:     "uuid preserved",
			input:    "Task ID: 550e8400-e29b-41d4-a716-446655440000",
			expected: "Task ID: 550e8400-e29b-41d4-a716-446655440000",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactSecrets(tc.input)
			if out != tc.expected {
				t.Errorf("expected %q, got %q", tc.expected, out)
			}
		})
	}
}

func TestRedactJSON(t *testing.T) {
	raw := json.RawMessage("{\n" +
		"\t\"stdout\": \"Running with key AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz12345678\",\n" + // secret-scan:allow
		"\t\"api_key\": \"privatekey123\",\n" +
		"\t\"task_id\": \"550e8400-e29b-41d4-a716-446655440000\"\n" +
		"}")

	redacted := RedactJSON(raw)
	str := string(redacted)

	if strings.Contains(str, "AIzaSy") {
		t.Errorf("raw key not redacted from JSON: %s", str)
	}
	if strings.Contains(str, "privatekey123") {
		t.Errorf("password/key value not redacted from JSON: %s", str)
	}
	if !strings.Contains(str, "550e8400-e29b-41d4-a716-446655440000") {
		t.Errorf("UUID was wrongly redacted: %s", str)
	}
}
