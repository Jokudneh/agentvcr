package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"agentvcr/cassette"
	"agentvcr/chaos"
)

func TestRecordThenOfflineReplayJSONAndSSE(t *testing.T) {
	var upstreamHits atomic.Int32

	// Mock upstream LLM API serving both standard JSON and multi-chunk SSE streams.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if r.URL.Path == "/v1/chat/completions" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			frames := []string{
				"data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n",
				"data: {\"choices\":[{\"delta\":{\"content\":\" AgentVCR\"}}]}\n\n",
				"data: {\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\n",
				"data: [DONE]\n\n",
			}
			for _, f := range frames {
				_, _ = io.WriteString(w, f)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"resp_1","usage":{"input_tokens":8,"output_tokens":4},"output":"ok"}`)
	}))

	cassettePath := filepath.Join(t.TempDir(), "session.jsonl")
	writer, err := cassette.OpenWriter(cassettePath, true)
	if err != nil {
		t.Fatalf("OpenWriter: %v", err)
	}

	recHandler, err := NewHandler(Options{
		Mode:        ModeRecord,
		UpstreamURL: upstream.URL,
		Writer:      writer,
	})
	if err != nil {
		t.Fatalf("NewHandler(record): %v", err)
	}
	recServer := httptest.NewServer(recHandler)
	defer recServer.Close()

	fakeSecret := "sk-ant-" + "api03-secretvalue1234567890abcdef"

	// 1. Record SSE call.
	ssePayload := `{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"say hi"}]}`
	req1, _ := http.NewRequest("POST", recServer.URL+"/v1/chat/completions", strings.NewReader(ssePayload))
	req1.Header.Set("Authorization", "Bearer "+fakeSecret)
	req1.Header.Set("Content-Type", "application/json")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("record SSE request: %v", err)
	}
	recordedSSE, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()

	// 2. Record JSON call.
	jsonPayload := `{"model":"claude-sonnet","prompt":"ping"}`
	req2, _ := http.NewRequest("POST", recServer.URL+"/v1/messages", strings.NewReader(jsonPayload))
	req2.Header.Set("X-Api-Key", fakeSecret)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("record JSON request: %v", err)
	}
	recordedJSON, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()

	_ = writer.Close()
	// Shut down upstream completely to prove offline replay makes zero upstream calls.
	upstream.Close()

	if upstreamHits.Load() != 2 {
		t.Fatalf("expected 2 upstream hits during record, got %d", upstreamHits.Load())
	}

	// Verify cassette file never persisted the API key.
	rawDisk, err := os.ReadFile(cassettePath)
	if err != nil {
		t.Fatalf("ReadFile cassette: %v", err)
	}
	if strings.Contains(string(rawDisk), fakeSecret) {
		t.Fatal("API key leaked into recorded cassette file")
	}

	// 3. Replay both calls completely offline with different JSON key order.
	entries, err := cassette.LoadAll(cassettePath)
	if err != nil || len(entries) != 2 {
		t.Fatalf("LoadAll: len=%d err=%v", len(entries), err)
	}

	replayHandler, err := NewHandler(Options{
		Mode:        ModeReplay,
		ReplayIndex: cassette.NewReplayIndex(entries, false),
		ReplaySpeed: 0,
	})
	if err != nil {
		t.Fatalf("NewHandler(replay): %v", err)
	}
	replayServer := httptest.NewServer(replayHandler)
	defer replayServer.Close()

	// Reordered JSON keys must still hit the exact canonical fingerprint.
	reorderedSSE := `{"messages":[{"content":"say hi","role":"user"}],"stream":true,"model":"gpt-5"}`
	rResp1, err := http.Post(replayServer.URL+"/v1/chat/completions", "application/json", strings.NewReader(reorderedSSE))
	if err != nil {
		t.Fatalf("replay SSE: %v", err)
	}
	replayedSSE, _ := io.ReadAll(rResp1.Body)
	_ = rResp1.Body.Close()
	if !bytes.Equal(replayedSSE, recordedSSE) {
		t.Fatalf("replayed SSE mismatch:\ngot:  %q\nwant: %q", string(replayedSSE), string(recordedSSE))
	}

	rResp2, err := http.Post(replayServer.URL+"/v1/messages", "application/json", strings.NewReader(`{"prompt":"ping","model":"claude-sonnet"}`))
	if err != nil {
		t.Fatalf("replay JSON: %v", err)
	}
	replayedJSON, _ := io.ReadAll(rResp2.Body)
	_ = rResp2.Body.Close()
	if !bytes.Equal(replayedJSON, recordedJSON) {
		t.Fatalf("replayed JSON mismatch: got %q want %q", string(replayedJSON), string(recordedJSON))
	}

	// Unrecorded prompt returns clean 404 cassette miss.
	missResp, err := http.Post(replayServer.URL+"/v1/messages", "application/json", strings.NewReader(`{"prompt":"never-recorded"}`))
	if err != nil {
		t.Fatalf("miss request: %v", err)
	}
	_ = missResp.Body.Close()
	if missResp.StatusCode != http.StatusNotFound || missResp.Header.Get("X-AgentVCR-Miss") != "true" {
		t.Fatalf("expected 404 cassette miss, got %d", missResp.StatusCode)
	}
}

func TestChaosInjectionRateLimitAndSSETruncation(t *testing.T) {
	entries := []cassette.Entry{
		{
			Fingerprint: cassette.Fingerprint("POST", "/v1/chat", "", []byte(`{"p":"hi"}`), nil),
			Response: cassette.ResponseRecord{
				StatusCode: 200,
				IsSSE:      true,
				Chunks: []cassette.SSEChunk{
					{Data: "data: {\"chunk\":1}\n\n"},
					{Data: "data: {\"chunk\":2}\n\n"},
					{Data: "data: [DONE]\n\n"},
				},
			},
		},
	}

	// 1. 100% HTTP 429 chaos.
	c429, _ := chaos.New(chaos.Config{Seed: 1, RateLimitRate: 1.0})
	h429, _ := NewHandler(Options{
		Mode:        ModeReplay,
		ReplayIndex: cassette.NewReplayIndex(entries, true),
		Chaos:       c429,
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v1/chat", strings.NewReader(`{"p":"hi"}`))
	h429.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("X-AgentVCR-Chaos") != "rate_limit_429" {
		t.Fatalf("expected 429 chaos response, got code=%d header=%q", rec.Code, rec.Header().Get("X-AgentVCR-Chaos"))
	}

	// 2. 100% SSE mid-stream truncation chaos.
	cTrunc, _ := chaos.New(chaos.Config{Seed: 2, TruncateSSERate: 1.0})
	hTrunc, _ := NewHandler(Options{
		Mode:        ModeReplay,
		ReplayIndex: cassette.NewReplayIndex(entries, true),
		Chaos:       cTrunc,
	})
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/v1/chat", strings.NewReader(`{"p":"hi"}`))
	hTrunc.ServeHTTP(rec2, req2)
	if rec2.Header().Get("X-AgentVCR-Chaos") != "truncate_sse" || strings.Contains(rec2.Body.String(), "[DONE]") {
		t.Fatalf("expected truncated SSE stream, got header=%q body=%q", rec2.Header().Get("X-AgentVCR-Chaos"), rec2.Body.String())
	}
}

func BenchmarkReplaySSE(b *testing.B) {
	body := []byte(`{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"bench"}]}`)
	fp := cassette.Fingerprint("POST", "/v1/chat/completions", "", body, nil)
	entries := []cassette.Entry{
		{
			Fingerprint: fp,
			Response: cassette.ResponseRecord{
				StatusCode: 200,
				IsSSE:      true,
				Chunks: []cassette.SSEChunk{
					{Data: "data: {\"delta\":\"a\"}\n\n"},
					{Data: "data: {\"delta\":\"b\"}\n\n"},
					{Data: "data: [DONE]\n\n"},
				},
			},
		},
	}
	h, _ := NewHandler(Options{
		Mode:        ModeReplay,
		ReplayIndex: cassette.NewReplayIndex(entries, true),
		ReplaySpeed: 0,
	})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/v1/chat/completions", bytes.NewReader(body))
		h.ServeHTTP(rec, req)
	}
}
