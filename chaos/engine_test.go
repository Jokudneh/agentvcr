package chaos

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestValidationAndDeterministicFaults(t *testing.T) {
	if _, err := New(Config{RateLimitRate: 1.5}); err == nil {
		t.Fatal("expected validation error for rate > 1.0")
	}

	e1, err := New(Config{Seed: 42, RateLimitRate: 0.5, ServerErrorRate: 0.5})
	if err != nil {
		t.Fatalf("New e1: %v", err)
	}
	e2, err := New(Config{Seed: 42, RateLimitRate: 0.5, ServerErrorRate: 0.5})
	if err != nil {
		t.Fatalf("New e2: %v", err)
	}

	for i := 0; i < 20; i++ {
		if a, b := e1.DecidePreRequest(), e2.DecidePreRequest(); a != b {
			t.Fatalf("seeded chaos diverged at %d: %s != %s", i, a, b)
		}
	}
}

func TestWriteFaultResponseAndCanceledLatency(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteFaultResponse(rec, ActionRateLimit)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("unexpected 429 fault response: code=%d retry=%q", rec.Code, rec.Header().Get("Retry-After"))
	}

	eng, _ := New(Config{ExtraLatency: 5 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := eng.ApplyLatency(ctx); err == nil {
		t.Fatal("expected context deadline error during canceled latency sleep")
	}
}
