package chaos

import (
	"context"
	crand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"
)

// Action identifies the fault selected by the chaos engine for a given request.
type Action string

const (
	ActionNone        Action = "none"
	ActionRateLimit   Action = "rate_limit_429"
	ActionServerError Action = "server_error_503"
	ActionTruncateSSE Action = "truncate_sse"
	ActionCorruptJSON Action = "corrupt_json"
)

// Config controls fault injection probabilities (0.0..1.0) and optional artificial latency.
type Config struct {
	Seed            uint64
	RateLimitRate   float64
	ServerErrorRate float64
	TruncateSSERate float64
	CorruptJSONRate float64
	ExtraLatency    time.Duration
}

// Enabled reports whether any fault or latency injection is active.
func (c Config) Enabled() bool {
	return c.RateLimitRate > 0 ||
		c.ServerErrorRate > 0 ||
		c.TruncateSSERate > 0 ||
		c.CorruptJSONRate > 0 ||
		c.ExtraLatency > 0
}

// Validate checks that all configured fault probabilities are within [0, 1].
func (c Config) Validate() error {
	for name, rate := range map[string]float64{
		"rate_limit_rate":   c.RateLimitRate,
		"server_error_rate": c.ServerErrorRate,
		"truncate_sse_rate": c.TruncateSSERate,
		"corrupt_json_rate": c.CorruptJSONRate,
	} {
		if rate < 0 || rate > 1 {
			return fmt.Errorf("chaos %s must be between 0.0 and 1.0 (got %v)", name, rate)
		}
	}
	if c.ExtraLatency < 0 {
		return errors.New("chaos extra_latency must be >= 0")
	}
	return nil
}

// Engine evaluates per-request chaos decisions using a thread-safe deterministic PRNG.
type Engine struct {
	mu  sync.Mutex
	cfg Config
	rng *rand.Rand
}

// New constructs a validated chaos Engine.
func New(cfg Config) (*Engine, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	var s1, s2 uint64
	if cfg.Seed != 0 {
		s1 = cfg.Seed
		s2 = cfg.Seed ^ 0x9e3779b97f4a7c15
	} else {
		var buf [16]byte
		_, _ = crand.Read(buf[:])
		s1 = binary.LittleEndian.Uint64(buf[:8])
		s2 = binary.LittleEndian.Uint64(buf[8:])
	}
	return &Engine{
		cfg: cfg,
		rng: rand.New(rand.NewPCG(s1, s2)),
	}, nil
}

// DecidePreRequest evaluates faults that short-circuit before upstream or replay delivery (429/503).
func (e *Engine) DecidePreRequest() Action {
	if e == nil || !e.cfg.Enabled() {
		return ActionNone
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.cfg.RateLimitRate > 0 && e.rng.Float64() < e.cfg.RateLimitRate {
		return ActionRateLimit
	}
	if e.cfg.ServerErrorRate > 0 && e.rng.Float64() < e.cfg.ServerErrorRate {
		return ActionServerError
	}
	return ActionNone
}

// DecideResponseFault evaluates response-level faults (mid-stream SSE truncation or corrupt JSON).
func (e *Engine) DecideResponseFault(isSSE bool) Action {
	if e == nil || !e.cfg.Enabled() {
		return ActionNone
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if isSSE {
		if e.cfg.TruncateSSERate > 0 && e.rng.Float64() < e.cfg.TruncateSSERate {
			return ActionTruncateSSE
		}
		return ActionNone
	}
	if e.cfg.CorruptJSONRate > 0 && e.rng.Float64() < e.cfg.CorruptJSONRate {
		return ActionCorruptJSON
	}
	return ActionNone
}

// ApplyLatency sleeps for ExtraLatency while respecting request cancellation.
func (e *Engine) ApplyLatency(ctx context.Context) error {
	if e == nil || e.cfg.ExtraLatency <= 0 {
		return nil
	}
	timer := time.NewTimer(e.cfg.ExtraLatency)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// WriteFaultResponse writes a realistic provider-compatible error response for pre-request chaos faults.
func WriteFaultResponse(w http.ResponseWriter, action Action) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-AgentVCR-Chaos", string(action))

	switch action {
	case ActionRateLimit:
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"type":"rate_limit_error","message":"Injected 429 rate limit by agentvcr chaos engine"}}` + "\n"))
	case ActionServerError:
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"type":"overloaded_error","message":"Injected 503 service unavailable by agentvcr chaos engine"}}` + "\n"))
	case ActionCorruptJSON:
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"chaos-corrupt","choices":[{"message":{"content":"truncated mid-json`))
	}
}
