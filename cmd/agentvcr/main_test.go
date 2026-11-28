package main

import (
	"os"
	"path/filepath"
	"testing"

	"agentvcr/cassette"
)

func TestRunInspectAndDiffExitCodes(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "base.jsonl")
	candPath := filepath.Join(dir, "cand.jsonl")

	writeFixture := func(path string, model string) {
		w, err := cassette.OpenWriter(path, true)
		if err != nil {
			t.Fatalf("OpenWriter: %v", err)
		}
		_, err = w.Append(cassette.Entry{
			Fingerprint: cassette.Fingerprint("POST", "/v1/messages", "", []byte(`{"model":"`+model+`"}`), nil),
			LatencyMs:   120,
			Usage:       &cassette.UsageStats{InputTokens: 100, OutputTokens: 50, TotalTokens: 150},
			Request:     cassette.RequestRecord{Method: "POST", Path: "/v1/messages", Model: model},
			Response:    cassette.ResponseRecord{StatusCode: 200, Body: `{"ok":true}`},
		})
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		_ = w.Close()
	}

	writeFixture(basePath, "gpt-5")
	writeFixture(candPath, "claude-sonnet-4")

	// Silence stdout during CLI subcommand invocation.
	origStdout := os.Stdout
	devNull, _ := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	os.Stdout = devNull
	defer func() {
		os.Stdout = origStdout
		_ = devNull.Close()
	}()

	if code := runInspect([]string{basePath}); code != 0 {
		t.Fatalf("runInspect text returned %d, want 0", code)
	}
	if code := runInspect([]string{"--json", basePath}); code != 0 {
		t.Fatalf("runInspect json returned %d, want 0", code)
	}
	if code := runDiff([]string{"--fail-on-drift", basePath, basePath}); code != 0 {
		t.Fatalf("runDiff identical returned %d, want 0", code)
	}
	if code := runDiff([]string{"--fail-on-drift", basePath, candPath}); code != 1 {
		t.Fatalf("runDiff drifted returned %d, want 1", code)
	}
}
