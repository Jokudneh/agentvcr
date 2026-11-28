package cassette

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var sensitiveHeaders = map[string]struct{}{
	"authorization":       {},
	"proxy-authorization": {},
	"x-api-key":           {},
	"api-key":             {},
	"x-goog-api-key":      {},
	"x-auth-token":        {},
	"cookie":              {},
	"set-cookie":          {},
	"anthropic-api-key":   {},
	"openai-organization": {},
}

// Linear-time (RE2) provider secret patterns scrubbed before persisting cassettes to disk.
var bodySecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,120}\b`),
	regexp.MustCompile(`\bsk-(?:proj|live|svcacct)-[A-Za-z0-9_-]{20,160}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{30,80}\b`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
}

// RedactHeaders returns a deep copy of HTTP headers with auth and cookie values scrubbed.
func RedactHeaders(h http.Header) map[string][]string {
	if len(h) == 0 {
		return nil
	}
	out := make(map[string][]string, len(h))
	for k, vals := range h {
		lower := strings.ToLower(k)
		if _, secret := sensitiveHeaders[lower]; secret {
			out[k] = []string{"[REDACTED]"}
			continue
		}
		cp := make([]string, len(vals))
		for i, v := range vals {
			cp[i] = RedactSecrets(v)
		}
		out[k] = cp
	}
	return out
}

// RedactQuery removes sensitive query parameters such as ?key=... before saving.
func RedactQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	for k := range vals {
		lower := strings.ToLower(k)
		if lower == "key" || lower == "api_key" || lower == "apikey" || lower == "token" {
			vals.Set(k, "REDACTED")
		}
	}
	return vals.Encode()
}

// RedactSecrets masks known provider API keys inside arbitrary text payloads.
func RedactSecrets(text string) string {
	if len(text) < 20 {
		return text
	}
	out := text
	for _, re := range bodySecretPatterns {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}
