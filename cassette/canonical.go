package cassette

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strings"
)

// Fingerprint computes a deterministic SHA-256 key for an HTTP request.
// JSON request bodies are canonicalized (sorted object keys, stripped whitespace)
// so semantically identical requests produce the exact same fingerprint.
func Fingerprint(method, path, rawQuery string, body []byte, ignoreFields []string) string {
	h := sha256.New()
	h.Write([]byte(strings.ToUpper(strings.TrimSpace(method))))
	h.Write([]byte{0})
	h.Write([]byte(path))
	h.Write([]byte{0})
	h.Write([]byte(canonicalQuery(rawQuery)))
	h.Write([]byte{0})

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 {
		if canon, ok := canonicalJSON(trimmed, ignoreFields); ok {
			h.Write(canon)
		} else {
			h.Write(trimmed)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func canonicalQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return rawQuery
	}
	// Strip API key query parameters (e.g. Gemini ?key=...) from matching fingerprints.
	for k := range vals {
		lower := strings.ToLower(k)
		if lower == "key" || lower == "api_key" || lower == "apikey" || lower == "token" {
			delete(vals, k)
		}
	}
	return vals.Encode()
}

func canonicalJSON(raw []byte, ignoreFields []string) ([]byte, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, false
	}

	ignoreSet := make(map[string]struct{}, len(ignoreFields))
	for _, f := range ignoreFields {
		ignoreSet[f] = struct{}{}
	}

	cleaned := stripIgnored(parsed, ignoreSet)
	var buf bytes.Buffer
	if err := writeCanonical(&buf, cleaned); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

func stripIgnored(v any, ignore map[string]struct{}) any {
	switch node := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(node))
		for k, val := range node {
			if _, skip := ignore[k]; skip {
				continue
			}
			out[k] = stripIgnored(val, ignore)
		}
		return out
	case []any:
		out := make([]any, len(node))
		for i, item := range node {
			out[i] = stripIgnored(item, ignore)
		}
		return out
	default:
		return v
	}
}

func writeCanonical(buf *bytes.Buffer, v any) error {
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonical(buf, node[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, item := range node {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonical(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		b, err := json.Marshal(node)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil
	}
}

// ExtractModel pulls the "model" field from an OpenAI/Anthropic/Ollama JSON request body.
func ExtractModel(body []byte) string {
	var envelope struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.Model != "" {
		return envelope.Model
	}
	return ""
}
