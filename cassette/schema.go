package cassette

import "time"

// Version identifies the JSONL cassette schema revision.
const SchemaVersion = 1

// SSEChunk stores one captured Server-Sent Events frame with its relative arrival delay.
type SSEChunk struct {
	DeltaMs int64  `json:"delta_ms"`
	Data    string `json:"data"`
}

// UsageStats captures normalized token usage across OpenAI, Anthropic, and Gemini payloads.
type UsageStats struct {
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
	TotalTokens  int `json:"total_tokens,omitempty"`
}

// RequestRecord stores the redacted, canonicalized outbound LLM API request.
type RequestRecord struct {
	Method  string              `json:"method"`
	Path    string              `json:"path"`
	Query   string              `json:"query,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    string              `json:"body,omitempty"`
	Model   string              `json:"model,omitempty"`
}

// ResponseRecord stores either a full response body or ordered SSE streaming chunks.
type ResponseRecord struct {
	StatusCode int                 `json:"status_code"`
	Headers    map[string][]string `json:"headers,omitempty"`
	IsSSE      bool                `json:"is_sse"`
	Body       string              `json:"body,omitempty"`
	Chunks     []SSEChunk          `json:"chunks,omitempty"`
}

// Entry represents a single recorded HTTP or SSE interaction in a JSONL cassette file.
type Entry struct {
	SchemaVersion int            `json:"schema_version"`
	Sequence      int            `json:"seq"`
	Timestamp     time.Time      `json:"timestamp"`
	Fingerprint   string         `json:"fingerprint"`
	LatencyMs     int64          `json:"latency_ms"`
	Usage         *UsageStats    `json:"usage,omitempty"`
	Request       RequestRecord  `json:"request"`
	Response      ResponseRecord `json:"response"`
}
