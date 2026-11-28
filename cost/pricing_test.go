package cost

import (
	"testing"

	"agentvcr/cassette"
)

func TestLookupAndEstimate(t *testing.T) {
	rates, ok := Lookup("openai/gpt-5-2026-01")
	if !ok || rates.InputPerMillion != 1.25 || rates.OutputPerMillion != 10.00 {
		t.Fatalf("unexpected gpt-5 rates: %+v ok=%v", rates, ok)
	}

	entry := cassette.Entry{
		Request: cassette.RequestRecord{Model: "claude-sonnet-4-20250514"},
		Usage:   &cassette.UsageStats{InputTokens: 100_000, OutputTokens: 10_000},
	}
	usd, ok := EstimateEntryUSD(entry)
	if !ok {
		t.Fatal("expected known estimate for claude-sonnet-4")
	}
	// 0.1M * $3 + 0.01M * $15 = $0.30 + $0.15 = $0.45
	if usd != 0.45 {
		t.Fatalf("expected $0.45, got $%f", usd)
	}

	if _, ok := Lookup("local-custom-gguf"); ok {
		t.Fatal("expected unknown model to return ok=false")
	}
}
