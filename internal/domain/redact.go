package domain

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	// urlCredentialsRegex redacts embedded basic auth credentials: http://user:pass@host
	urlCredentialsRegex = regexp.MustCompile(`(https?://[^:\s]+:)([^@\s]+)(@)`)

	// urlTokenParamRegex redacts token and key query parameters
	urlTokenParamRegex = regexp.MustCompile(`(?i)(token|api_?key|secret|password|auth|bearer)=([^&\s"']+)`)

	// knownSecretPrefixRegex redacts known API key formats
	knownSecretPrefixRegex = regexp.MustCompile(`\b(AIzaSy[A-Za-z0-9_-]{33}|gh[pous]_[A-Za-z0-9]{36}|sk-[A-Za-z0-9_-]{20,}|griffin_[A-Za-z0-9_-]{16,})\b`)

	// genericLongTokenRegex redacts 32+ char alphanumeric tokens (UUIDs with dashes excluded or included)
	genericLongTokenRegex = regexp.MustCompile(`\b[A-Za-z0-9_-]{32,}\b`)
)

// RedactSecrets scans a text string and replaces potential keys, tokens, and credentials with [REDACTED].
func RedactSecrets(s string) string {
	if s == "" {
		return s
	}

	// 1. Redact embedded URL credentials
	s = urlCredentialsRegex.ReplaceAllString(s, "${1}[REDACTED]${3}")

	// 2. Redact token URL parameters
	s = urlTokenParamRegex.ReplaceAllString(s, "${1}=[REDACTED]")

	// 3. Redact known prefixes
	s = knownSecretPrefixRegex.ReplaceAllString(s, "[REDACTED]")

	// 4. Redact generic 32+ char continuous token strings
	s = genericLongTokenRegex.ReplaceAllStringFunc(s, func(match string) string {
		// Preserve standard UUIDs formatted with dashes (8-4-4-4-12 = 36 chars) if purely hex with dashes
		if isStandardUUID(match) {
			return match
		}
		// If it looks like a long continuous path or URL, don't blindly redact unless it has no slashes
		if strings.Contains(match, "/") {
			return match
		}
		return "[REDACTED]"
	})

	return s
}

// isStandardUUID checks if string matches standard 8-4-4-4-12 hex UUID format
func isStandardUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	if s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// RedactJSON cleanses secret patterns inside JSON payloads.
func RedactJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage("{}")
	}

	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		// If not valid JSON, treat as raw text
		return json.RawMessage(RedactSecrets(string(raw)))
	}

	redacted := redactRecursive(parsed)
	out, err := json.Marshal(redacted)
	if err != nil {
		return raw
	}
	return json.RawMessage(out)
}

func redactRecursive(val any) any {
	switch v := val.(type) {
	case string:
		return RedactSecrets(v)
	case map[string]any:
		res := make(map[string]any, len(v))
		for k, item := range v {
			lowerK := strings.ToLower(k)
			if strings.Contains(lowerK, "token") || strings.Contains(lowerK, "secret") ||
				strings.Contains(lowerK, "password") || strings.Contains(lowerK, "key") {
				if s, ok := item.(string); ok && len(s) > 0 {
					res[k] = "[REDACTED]"
					continue
				}
			}
			res[k] = redactRecursive(item)
		}
		return res
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			res[i] = redactRecursive(item)
		}
		return res
	default:
		return v
	}
}
