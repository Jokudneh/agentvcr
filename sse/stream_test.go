package sse

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestTeeCaptureReplayAndTruncation(t *testing.T) {
	rawStream := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Hello"}}]}`,
		``,
		`data: {"choices":[{"delta":{"content":" world"}}]}`,
		``,
		`data: {"usage":{"prompt_tokens":12,"completion_tokens":4,"total_tokens":16}}`,
		``,
		`data: [DONE]`,
		``,
		``,
	}, "\n")

	var liveDst bytes.Buffer
	chunks, err := TeeAndCapture(context.Background(), strings.NewReader(rawStream), &liveDst)
	if err != nil {
		t.Fatalf("TeeAndCapture: %v", err)
	}
	if liveDst.String() != rawStream {
		t.Fatalf("live forwarded stream mismatch:\ngot:  %q\nwant: %q", liveDst.String(), rawStream)
	}
	if len(chunks) != 4 {
		t.Fatalf("expected 4 SSE frames, got %d", len(chunks))
	}

	usage := ExtractUsageFromSSE(chunks)
	if usage == nil || usage.InputTokens != 12 || usage.OutputTokens != 4 || usage.TotalTokens != 16 {
		t.Fatalf("unexpected SSE usage: %+v", usage)
	}

	var replayed bytes.Buffer
	if err := Replay(context.Background(), &replayed, chunks, 0, 0); err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if replayed.String() != rawStream {
		t.Fatal("replayed SSE stream does not match original")
	}

	var truncated bytes.Buffer
	if err := Replay(context.Background(), &truncated, chunks, 0, 2); err != nil {
		t.Fatalf("truncated Replay: %v", err)
	}
	if len(truncated.String()) >= len(rawStream) || strings.Contains(truncated.String(), "[DONE]") {
		t.Fatalf("expected truncated stream before [DONE], got: %q", truncated.String())
	}
}

func TestExtractUsageAcrossProviders(t *testing.T) {
	anthropic := ExtractUsageFromJSON([]byte(`{"usage":{"input_tokens":100,"output_tokens":45}}`))
	if anthropic == nil || anthropic.InputTokens != 100 || anthropic.OutputTokens != 45 || anthropic.TotalTokens != 145 {
		t.Fatalf("anthropic usage mismatch: %+v", anthropic)
	}

	gemini := ExtractUsageFromJSON([]byte(`{"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":20,"totalTokenCount":70}}`))
	if gemini == nil || gemini.InputTokens != 50 || gemini.OutputTokens != 20 || gemini.TotalTokens != 70 {
		t.Fatalf("gemini usage mismatch: %+v", gemini)
	}
}
