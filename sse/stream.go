package sse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"agentvcr/cassette"
)

// IsEventStream reports whether a Content-Type header represents Server-Sent Events.
func IsEventStream(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream")
}

// TeeAndCapture forwards an SSE stream live to dst (flushing after every event frame)
// while recording each frame and its inter-frame arrival delay in milliseconds.
func TeeAndCapture(ctx context.Context, src io.Reader, dst io.Writer) ([]cassette.SSEChunk, error) {
	reader := bufio.NewReaderSize(src, 32*1024)
	flusher, _ := dst.(http.Flusher)

	var chunks []cassette.SSEChunk
	var frameBuf bytes.Buffer
	lastArrival := time.Now()

	flushFrame := func() error {
		if frameBuf.Len() == 0 {
			return nil
		}
		raw := frameBuf.Bytes()
		if _, err := dst.Write(raw); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		now := time.Now()
		delta := now.Sub(lastArrival).Milliseconds()
		if delta < 0 {
			delta = 0
		}
		lastArrival = now
		chunks = append(chunks, cassette.SSEChunk{
			DeltaMs: delta,
			Data:    cassette.RedactSecrets(string(raw)),
		})
		frameBuf.Reset()
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return chunks, err
		}
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			frameBuf.Write(line)
			// Blank line ("\n" or "\r\n") terminates an SSE event frame.
			if bytes.Equal(line, []byte("\n")) || bytes.Equal(line, []byte("\r\n")) {
				if writeErr := flushFrame(); writeErr != nil {
					return chunks, writeErr
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				if writeErr := flushFrame(); writeErr != nil {
					return chunks, writeErr
				}
				return chunks, nil
			}
			return chunks, err
		}
	}
}

// Replay writes recorded SSE chunks to dst.
// speed == 0 replays instantaneously; speed == 1.0 preserves recorded timing; speed == 2.0 is 2x faster.
// If truncateAt > 0 and truncateAt <= len(chunks), replay aborts mid-frame at that chunk to simulate a torn stream.
func Replay(ctx context.Context, dst io.Writer, chunks []cassette.SSEChunk, speed float64, truncateAt int) error {
	flusher, _ := dst.(http.Flusher)

	for i, chunk := range chunks {
		if speed > 0 && chunk.DeltaMs > 0 {
			wait := time.Duration(float64(chunk.DeltaMs)/speed) * time.Millisecond
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			}
		} else if err := ctx.Err(); err != nil {
			return err
		}

		payload := chunk.Data
		if truncateAt > 0 && i+1 == truncateAt {
			// Cut right through the middle of the frame to test client error recovery.
			cut := len(payload) / 2
			if cut < 1 {
				cut = 1
			}
			_, err := io.WriteString(dst, payload[:cut])
			if flusher != nil {
				flusher.Flush()
			}
			return err
		}

		if _, err := io.WriteString(dst, payload); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	return nil
}

// ExtractUsageFromJSON parses token counts from OpenAI, Anthropic, or Gemini JSON bodies.
func ExtractUsageFromJSON(body []byte) *cassette.UsageStats {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	var doc struct {
		Usage *struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
			TotalTokens      int `json:"total_tokens"`
			InputTokens      int `json:"input_tokens"`
			OutputTokens     int `json:"output_tokens"`
		} `json:"usage"`
		Message *struct {
			Usage *struct {
				InputTokens  int `json:"input_tokens"`
				OutputTokens int `json:"output_tokens"`
			} `json:"usage"`
		} `json:"message"`
		UsageMetadata *struct {
			PromptTokenCount     int `json:"promptTokenCount"`
			CandidatesTokenCount int `json:"candidatesTokenCount"`
			TotalTokenCount      int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil
	}

	var stats cassette.UsageStats
	if doc.Usage != nil {
		if doc.Usage.PromptTokens > 0 || doc.Usage.CompletionTokens > 0 || doc.Usage.TotalTokens > 0 {
			stats.InputTokens = doc.Usage.PromptTokens
			stats.OutputTokens = doc.Usage.CompletionTokens
			stats.TotalTokens = doc.Usage.TotalTokens
		} else {
			stats.InputTokens = doc.Usage.InputTokens
			stats.OutputTokens = doc.Usage.OutputTokens
		}
	}
	if doc.Message != nil && doc.Message.Usage != nil {
		if stats.InputTokens == 0 {
			stats.InputTokens = doc.Message.Usage.InputTokens
		}
		if stats.OutputTokens == 0 {
			stats.OutputTokens = doc.Message.Usage.OutputTokens
		}
	}
	if doc.UsageMetadata != nil {
		stats.InputTokens = doc.UsageMetadata.PromptTokenCount
		stats.OutputTokens = doc.UsageMetadata.CandidatesTokenCount
		stats.TotalTokens = doc.UsageMetadata.TotalTokenCount
	}
	if stats.TotalTokens == 0 && (stats.InputTokens > 0 || stats.OutputTokens > 0) {
		stats.TotalTokens = stats.InputTokens + stats.OutputTokens
	}
	if stats.InputTokens == 0 && stats.OutputTokens == 0 && stats.TotalTokens == 0 {
		return nil
	}
	return &stats
}

// ExtractUsageFromSSE aggregates token usage emitted across SSE data frames.
func ExtractUsageFromSSE(chunks []cassette.SSEChunk) *cassette.UsageStats {
	var merged cassette.UsageStats
	found := false
	for _, chunk := range chunks {
		for _, line := range strings.Split(chunk.Data, "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
			if payload == "" || payload == "[DONE]" {
				continue
			}
			if u := ExtractUsageFromJSON([]byte(payload)); u != nil {
				found = true
				if u.InputTokens > merged.InputTokens {
					merged.InputTokens = u.InputTokens
				}
				if u.OutputTokens > merged.OutputTokens {
					merged.OutputTokens = u.OutputTokens
				}
				if u.TotalTokens > merged.TotalTokens {
					merged.TotalTokens = u.TotalTokens
				}
			}
		}
	}
	if !found {
		return nil
	}
	if merged.TotalTokens == 0 {
		merged.TotalTokens = merged.InputTokens + merged.OutputTokens
	}
	return &merged
}
