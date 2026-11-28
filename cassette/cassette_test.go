package cassette

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestFingerprintCanonicalizationAndIgnoreFields(t *testing.T) {
	bodyA := []byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}],"request_id":"req-1"}`)
	bodyB := []byte(`{
		"request_id": "req-2",
		"messages": [ { "content": "hi", "role": "user" } ],
		"model": "gpt-5"
	}`)

	fpA := Fingerprint("POST", "/v1/chat/completions", "key=secret1&foo=bar", bodyA, []string{"request_id"})
	fpB := Fingerprint("post", "/v1/chat/completions", "foo=bar&key=secret2", bodyB, []string{"request_id"})

	if fpA != fpB {
		t.Fatalf("expected identical canonical fingerprints, got %s vs %s", fpA, fpB)
	}

	fpDiff := Fingerprint("POST", "/v1/chat/completions", "foo=bar", bodyA, nil)
	if fpDiff == fpA {
		t.Fatal("expected different fingerprint when volatile request_id is not ignored")
	}
}

func TestRedactionScrubsHeadersQueryAndBodySecrets(t *testing.T) {
	fakeAnthropic := "sk-ant-" + "api03-abcdefghijklmnopqrstuvwxyz123456"
	fakeGoogle := "AIza" + "SyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe"

	h := http.Header{}
	h.Set("Authorization", "Bearer "+fakeAnthropic)
	h.Set("X-Api-Key", fakeAnthropic)
	h.Set("Content-Type", "application/json")

	redHeaders := RedactHeaders(h)
	if redHeaders["Authorization"][0] != "[REDACTED]" {
		t.Fatalf("Authorization not redacted: %v", redHeaders["Authorization"])
	}
	if redHeaders["X-Api-Key"][0] != "[REDACTED]" {
		t.Fatalf("X-Api-Key not redacted: %v", redHeaders["X-Api-Key"])
	}
	if redHeaders["Content-Type"][0] != "application/json" {
		t.Fatalf("Content-Type unexpectedly modified: %v", redHeaders["Content-Type"])
	}

	redQuery := RedactQuery("key=" + fakeGoogle + "&alt=sse")
	if strings.Contains(redQuery, fakeGoogle) || !strings.Contains(redQuery, "alt=sse") {
		t.Fatalf("unexpected redacted query: %s", redQuery)
	}

	redBody := RedactSecrets(`{"token":"` + fakeAnthropic + `","g":"` + fakeGoogle + `"}`)
	if strings.Contains(redBody, fakeAnthropic) || strings.Contains(redBody, fakeGoogle) {
		t.Fatalf("secret leaked in body: %s", redBody)
	}
}

func TestWriterLoadAllAndSequentialReplayIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "run.jsonl")
	w, err := OpenWriter(path, true)
	if err != nil {
		t.Fatalf("OpenWriter: %v", err)
	}

	for i, body := range []string{`{"turn":1}`, `{"turn":2}`} {
		seq, err := w.Append(Entry{
			Fingerprint: "fp_same",
			Response:    ResponseRecord{StatusCode: 200, Body: body},
		})
		if err != nil {
			t.Fatalf("Append(%d): %v", i, err)
		}
		if seq != i+1 {
			t.Fatalf("expected seq %d, got %d", i+1, seq)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	entries, err := LoadAll(path)
	if err != nil || len(entries) != 2 {
		t.Fatalf("LoadAll: len=%d err=%v", len(entries), err)
	}

	strictIdx := NewReplayIndex(entries, false)
	e1, err := strictIdx.Lookup("fp_same")
	if err != nil || e1.Response.Body != `{"turn":1}` {
		t.Fatalf("first lookup failed: %+v err=%v", e1, err)
	}
	e2, err := strictIdx.Lookup("fp_same")
	if err != nil || e2.Response.Body != `{"turn":2}` {
		t.Fatalf("second lookup failed: %+v err=%v", e2, err)
	}
	if _, err := strictIdx.Lookup("fp_same"); err == nil {
		t.Fatal("expected exhaustion error on 3rd lookup when loop=false")
	}

	loopIdx := NewReplayIndex(entries, true)
	_, _ = loopIdx.Lookup("fp_same")
	_, _ = loopIdx.Lookup("fp_same")
	e3, err := loopIdx.Lookup("fp_same")
	if err != nil || e3.Response.Body != `{"turn":2}` {
		t.Fatalf("expected loop repeat of last entry, got %+v err=%v", e3, err)
	}
}

func BenchmarkCanonicalFingerprint(b *testing.B) {
	payload := []byte(`{"model":"gpt-5","temperature":0.2,"stream":true,"messages":[{"role":"system","content":"You are helpful."},{"role":"user","content":"Summarize this diff."}]}`)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Fingerprint("POST", "/v1/chat/completions", "alt=sse", payload, []string{"request_id"})
	}
}
