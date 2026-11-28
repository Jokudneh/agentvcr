package diff

import (
	"testing"

	"agentvcr/cassette"
)

func TestCompareIdenticalAndDriftedRuns(t *testing.T) {
	base := []cassette.Entry{
		{
			Sequence:    1,
			Fingerprint: "aaaaaaaaaaaa111111111111",
			LatencyMs:   120,
			Usage:       &cassette.UsageStats{InputTokens: 20, OutputTokens: 10, TotalTokens: 30},
			Request:     cassette.RequestRecord{Method: "POST", Path: "/v1/messages", Model: "claude-sonnet"},
			Response:    cassette.ResponseRecord{StatusCode: 200, Body: `{"ok":true}`},
		},
		{
			Sequence:    2,
			Fingerprint: "bbbbbbbbbbbb222222222222",
			LatencyMs:   200,
			Usage:       &cassette.UsageStats{InputTokens: 40, OutputTokens: 20, TotalTokens: 60},
			Request:     cassette.RequestRecord{Method: "POST", Path: "/v1/messages", Model: "claude-sonnet"},
			Response:    cassette.ResponseRecord{StatusCode: 200, IsSSE: true, Chunks: []cassette.SSEChunk{{Data: "data: a\n\n"}}},
		},
	}

	same := Compare(base, base)
	if same.HasDrift || same.Identical != 2 || same.TokenDelta != 0 {
		t.Fatalf("expected zero drift for identical runs: %+v", same)
	}

	cand := []cassette.Entry{
		{
			Sequence:    1,
			Fingerprint: "cccccccccccc333333333333",
			LatencyMs:   150,
			Usage:       &cassette.UsageStats{InputTokens: 25, OutputTokens: 15, TotalTokens: 40},
			Request:     cassette.RequestRecord{Method: "POST", Path: "/v1/messages", Model: "claude-opus"},
			Response:    cassette.ResponseRecord{StatusCode: 200, Body: `{"ok":true}`},
		},
		{
			Sequence:    2,
			Fingerprint: "bbbbbbbbbbbb222222222222",
			LatencyMs:   180,
			Usage:       &cassette.UsageStats{InputTokens: 40, OutputTokens: 30, TotalTokens: 70},
			Request:     cassette.RequestRecord{Method: "POST", Path: "/v1/messages", Model: "claude-sonnet"},
			Response:    cassette.ResponseRecord{StatusCode: 200, IsSSE: true, Chunks: []cassette.SSEChunk{{Data: "data: b\n\n"}}},
		},
		{
			Sequence:    3,
			Fingerprint: "dddddddddddd444444444444",
			LatencyMs:   50,
			Request:     cassette.RequestRecord{Method: "POST", Path: "/v1/messages", Model: "claude-sonnet"},
			Response:    cassette.ResponseRecord{StatusCode: 200, Body: `{"extra":1}`},
		},
	}

	rep := Compare(base, cand)
	if !rep.HasDrift || rep.Drifted != 2 || rep.Added != 1 || rep.TokenDelta != 20 {
		t.Fatalf("unexpected diff report: %+v", rep)
	}
	if rep.Entries[0].Kind != ChangePromptDrift || rep.Entries[1].Kind != ChangeResponseDrift || rep.Entries[2].Kind != ChangeAdded {
		t.Fatalf("unexpected entry kinds: %+v", rep.Entries)
	}
}
