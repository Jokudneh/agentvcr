package cost

import (
	"math"
	"strings"

	"agentvcr/cassette"
)

// ModelRates holds USD pricing per 1,000,000 tokens.
type ModelRates struct {
	InputPerMillion  float64
	OutputPerMillion float64
}

type rateEntry struct {
	prefix string
	rates  ModelRates
}

// Ordered from most-specific prefix to broadest family prefix.
var rateTable = []rateEntry{
	{"gpt-5-mini", ModelRates{InputPerMillion: 0.25, OutputPerMillion: 2.00}},
	{"gpt-5-nano", ModelRates{InputPerMillion: 0.05, OutputPerMillion: 0.40}},
	{"gpt-5", ModelRates{InputPerMillion: 1.25, OutputPerMillion: 10.00}},
	{"gpt-4.1-mini", ModelRates{InputPerMillion: 0.40, OutputPerMillion: 1.60}},
	{"gpt-4.1-nano", ModelRates{InputPerMillion: 0.10, OutputPerMillion: 0.40}},
	{"gpt-4.1", ModelRates{InputPerMillion: 2.00, OutputPerMillion: 8.00}},
	{"gpt-4o-mini", ModelRates{InputPerMillion: 0.15, OutputPerMillion: 0.60}},
	{"gpt-4o", ModelRates{InputPerMillion: 2.50, OutputPerMillion: 10.00}},
	{"o4-mini", ModelRates{InputPerMillion: 1.10, OutputPerMillion: 4.40}},
	{"o3-mini", ModelRates{InputPerMillion: 1.10, OutputPerMillion: 4.40}},
	{"o3", ModelRates{InputPerMillion: 2.00, OutputPerMillion: 8.00}},
	{"claude-opus-4", ModelRates{InputPerMillion: 15.00, OutputPerMillion: 75.00}},
	{"claude-sonnet-4", ModelRates{InputPerMillion: 3.00, OutputPerMillion: 15.00}},
	{"claude-3-7-sonnet", ModelRates{InputPerMillion: 3.00, OutputPerMillion: 15.00}},
	{"claude-3-5-sonnet", ModelRates{InputPerMillion: 3.00, OutputPerMillion: 15.00}},
	{"claude-3-5-haiku", ModelRates{InputPerMillion: 0.80, OutputPerMillion: 4.00}},
	{"claude-haiku-4", ModelRates{InputPerMillion: 0.80, OutputPerMillion: 4.00}},
	{"claude-sonnet", ModelRates{InputPerMillion: 3.00, OutputPerMillion: 15.00}},
	{"claude-opus", ModelRates{InputPerMillion: 15.00, OutputPerMillion: 75.00}},
	{"gemini-2.5-pro", ModelRates{InputPerMillion: 1.25, OutputPerMillion: 10.00}},
	{"gemini-2.5-flash", ModelRates{InputPerMillion: 0.15, OutputPerMillion: 0.60}},
	{"gemini-2.0-flash", ModelRates{InputPerMillion: 0.10, OutputPerMillion: 0.40}},
	{"deepseek-reasoner", ModelRates{InputPerMillion: 0.55, OutputPerMillion: 2.19}},
	{"deepseek-chat", ModelRates{InputPerMillion: 0.27, OutputPerMillion: 1.10}},
}

// Lookup returns approximate USD per-1M-token rates for a model identifier.
func Lookup(model string) (ModelRates, bool) {
	normalized := strings.ToLower(strings.TrimSpace(model))
	if normalized == "" {
		return ModelRates{}, false
	}
	// Strip provider namespaces like "openai/gpt-5" or "anthropic/claude-sonnet-4".
	if slash := strings.LastIndex(normalized, "/"); slash != -1 {
		normalized = normalized[slash+1:]
	}
	for _, entry := range rateTable {
		if strings.HasPrefix(normalized, entry.prefix) {
			return entry.rates, true
		}
	}
	return ModelRates{}, false
}

// EstimateEntryUSD computes approximate USD cost for a single cassette entry.
func EstimateEntryUSD(entry cassette.Entry) (float64, bool) {
	if entry.Usage == nil {
		return 0, false
	}
	rates, ok := Lookup(entry.Request.Model)
	if !ok {
		return 0, false
	}
	inCost := (float64(entry.Usage.InputTokens) / 1_000_000.0) * rates.InputPerMillion
	outCost := (float64(entry.Usage.OutputTokens) / 1_000_000.0) * rates.OutputPerMillion
	return roundUSD(inCost + outCost), true
}

// EstimateTotalUSD sums estimated USD costs across all known-model entries.
func EstimateTotalUSD(entries []cassette.Entry) float64 {
	total := 0.0
	for _, e := range entries {
		if usd, ok := EstimateEntryUSD(e); ok {
			total += usd
		}
	}
	return roundUSD(total)
}

func roundUSD(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
}
