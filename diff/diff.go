package diff

import (
	"fmt"
	"math"
	"strings"

	"agentvcr/cassette"
	"agentvcr/cost"
)

// ChangeKind classifies how a recorded step differed between two agent runs.
type ChangeKind string

const (
	ChangeIdentical       ChangeKind = "identical"
	ChangePromptDrift     ChangeKind = "prompt_drift"
	ChangeResponseDrift   ChangeKind = "response_drift"
	ChangeStatusRegressed ChangeKind = "status_changed"
	ChangeAdded           ChangeKind = "added"
	ChangeRemoved         ChangeKind = "removed"
)

// EntryDiff captures the side-by-side comparison for one sequence position.
type EntryDiff struct {
	Sequence        int        `json:"seq"`
	Kind            ChangeKind `json:"kind"`
	Method          string     `json:"method"`
	Path            string     `json:"path"`
	BaselineModel   string     `json:"baseline_model,omitempty"`
	CandidateModel  string     `json:"candidate_model,omitempty"`
	BaselineStatus  int        `json:"baseline_status,omitempty"`
	CandidateStatus int        `json:"candidate_status,omitempty"`
	LatencyDeltaMs  int64      `json:"latency_delta_ms"`
	TokenDelta      int        `json:"token_delta"`
	Notes           []string   `json:"notes,omitempty"`
}

// Report summarizes behavioral, latency, and token drift between two cassette files.
type Report struct {
	BaselineCount     int         `json:"baseline_count"`
	CandidateCount    int         `json:"candidate_count"`
	Identical         int         `json:"identical"`
	Drifted           int         `json:"drifted"`
	Added             int         `json:"added"`
	Removed           int         `json:"removed"`
	BaselineLatencyMs int64       `json:"baseline_latency_ms"`
	CandidateLatencyMs int64      `json:"candidate_latency_ms"`
	LatencyDeltaMs    int64       `json:"latency_delta_ms"`
	BaselineTokens     int         `json:"baseline_tokens"`
	CandidateTokens    int         `json:"candidate_tokens"`
	TokenDelta         int         `json:"token_delta"`
	BaselineCostUSD    float64     `json:"baseline_cost_usd"`
	CandidateCostUSD   float64     `json:"candidate_cost_usd"`
	CostDeltaUSD       float64     `json:"cost_delta_usd"`
	HasDrift           bool        `json:"has_drift"`
	Entries            []EntryDiff `json:"entries"`
}

// Compare diffs a baseline cassette run against a candidate cassette run.
func Compare(baseline, candidate []cassette.Entry) Report {
	rep := Report{
		BaselineCount:  len(baseline),
		CandidateCount: len(candidate),
	}

	maxLen := len(baseline)
	if len(candidate) > maxLen {
		maxLen = len(candidate)
	}
	rep.Entries = make([]EntryDiff, 0, maxLen)

	for i := 0; i < maxLen; i++ {
		seq := i + 1
		hasBase := i < len(baseline)
		hasCand := i < len(candidate)

		if hasBase {
			rep.BaselineLatencyMs += baseline[i].LatencyMs
			rep.BaselineTokens += totalTokens(baseline[i].Usage)
		}
		if hasCand {
			rep.CandidateLatencyMs += candidate[i].LatencyMs
			rep.CandidateTokens += totalTokens(candidate[i].Usage)
		}

		if hasBase && !hasCand {
			b := baseline[i]
			rep.Removed++
			rep.HasDrift = true
			rep.Entries = append(rep.Entries, EntryDiff{
				Sequence:       seq,
				Kind:           ChangeRemoved,
				Method:         b.Request.Method,
				Path:           b.Request.Path,
				BaselineModel:  b.Request.Model,
				BaselineStatus: b.Response.StatusCode,
				LatencyDeltaMs: -b.LatencyMs,
				TokenDelta:     -totalTokens(b.Usage),
				Notes:          []string{"call present in baseline but missing in candidate"},
			})
			continue
		}

		if !hasBase && hasCand {
			c := candidate[i]
			rep.Added++
			rep.HasDrift = true
			rep.Entries = append(rep.Entries, EntryDiff{
				Sequence:        seq,
				Kind:            ChangeAdded,
				Method:          c.Request.Method,
				Path:            c.Request.Path,
				CandidateModel:  c.Request.Model,
				CandidateStatus: c.Response.StatusCode,
				LatencyDeltaMs:  c.LatencyMs,
				TokenDelta:      totalTokens(c.Usage),
				Notes:           []string{"extra call added in candidate run"},
			})
			continue
		}

		b := baseline[i]
		c := candidate[i]
		ed := EntryDiff{
			Sequence:        seq,
			Method:          c.Request.Method,
			Path:            c.Request.Path,
			BaselineModel:   b.Request.Model,
			CandidateModel:  c.Request.Model,
			BaselineStatus:  b.Response.StatusCode,
			CandidateStatus: c.Response.StatusCode,
			LatencyDeltaMs:  c.LatencyMs - b.LatencyMs,
			TokenDelta:      totalTokens(c.Usage) - totalTokens(b.Usage),
		}

		if b.Fingerprint != c.Fingerprint {
			ed.Kind = ChangePromptDrift
			if b.Request.Model != c.Request.Model {
				ed.Notes = append(ed.Notes, fmt.Sprintf("model changed: %q -> %q", b.Request.Model, c.Request.Model))
			}
			if b.Request.Path != c.Request.Path {
				ed.Notes = append(ed.Notes, fmt.Sprintf("path changed: %s -> %s", b.Request.Path, c.Request.Path))
			} else {
				ed.Notes = append(ed.Notes, fmt.Sprintf("request fingerprint changed: %s -> %s", b.Fingerprint[:8], c.Fingerprint[:8]))
			}
			rep.Drifted++
			rep.HasDrift = true
		} else if b.Response.StatusCode != c.Response.StatusCode {
			ed.Kind = ChangeStatusRegressed
			ed.Notes = append(ed.Notes, fmt.Sprintf("HTTP status changed: %d -> %d", b.Response.StatusCode, c.Response.StatusCode))
			rep.Drifted++
			rep.HasDrift = true
		} else if responsePayload(b.Response) != responsePayload(c.Response) {
			ed.Kind = ChangeResponseDrift
			ed.Notes = append(ed.Notes, "response payload/stream output diverged for identical request")
			rep.Drifted++
			rep.HasDrift = true
		} else {
			ed.Kind = ChangeIdentical
			rep.Identical++
		}

		rep.Entries = append(rep.Entries, ed)
	}

	rep.LatencyDeltaMs = rep.CandidateLatencyMs - rep.BaselineLatencyMs
	rep.TokenDelta = rep.CandidateTokens - rep.BaselineTokens
	rep.BaselineCostUSD = cost.EstimateTotalUSD(baseline)
	rep.CandidateCostUSD = cost.EstimateTotalUSD(candidate)
	rep.CostDeltaUSD = math.Round((rep.CandidateCostUSD-rep.BaselineCostUSD)*1_000_000) / 1_000_000
	return rep
}

func totalTokens(u *cassette.UsageStats) int {
	if u == nil {
		return 0
	}
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.InputTokens + u.OutputTokens
}

func responsePayload(r cassette.ResponseRecord) string {
	if !r.IsSSE {
		return r.Body
	}
	var sb strings.Builder
	for _, ch := range r.Chunks {
		sb.WriteString(ch.Data)
	}
	return sb.String()
}
