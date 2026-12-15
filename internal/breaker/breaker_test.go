package breaker

import (
	"sync"
	"testing"
	"time"
)

func TestCircuitBreaker_StateTransitions(t *testing.T) {
	now := time.Unix(1700000000, 0)
	cb := New(Config{
		FailureThreshold:  3,
		Cooldown:          10 * time.Second,
		HalfOpenMaxProbes: 1,
		Now:               func() time.Time { return now },
	})

	target := "http://primary:9000"
	if got := cb.State(target); got != StateClosed {
		t.Fatalf("initial state = %v, want closed", got)
	}

	// 2 failures should keep circuit closed.
	cb.RecordFailure(target)
	cb.RecordFailure(target)
	if !cb.Allow(target) {
		t.Fatalf("expected Allow=true before threshold")
	}
	if got := cb.State(target); got != StateClosed {
		t.Fatalf("state after 2 failures = %v, want closed", got)
	}

	// Success resets consecutive failure count.
	cb.RecordSuccess(target)
	cb.RecordFailure(target)
	cb.RecordFailure(target)
	if got := cb.State(target); got != StateClosed {
		t.Fatalf("state after reset + 2 failures = %v, want closed", got)
	}

	// 3rd consecutive failure opens the circuit.
	cb.RecordFailure(target)
	if got := cb.State(target); got != StateOpen {
		t.Fatalf("state after 3rd failure = %v, want open", got)
	}
	if cb.Allow(target) {
		t.Fatalf("expected Allow=false while open")
	}

	// Advance past cooldown -> HalfOpen, allow 1 probe, reject 2nd concurrent probe.
	now = now.Add(10 * time.Second)
	if got := cb.State(target); got != StateHalfOpen {
		t.Fatalf("state after cooldown = %v, want half-open", got)
	}
	if !cb.Allow(target) {
		t.Fatalf("expected first half-open probe Allow=true")
	}
	if cb.Allow(target) {
		t.Fatalf("expected second concurrent half-open probe Allow=false")
	}

	// Probe failure re-opens circuit and resets cooldown.
	cb.RecordFailure(target)
	if got := cb.State(target); got != StateOpen {
		t.Fatalf("state after failed probe = %v, want open", got)
	}
	if cb.Allow(target) {
		t.Fatalf("expected Allow=false immediately after probe failure")
	}

	// Advance past cooldown again -> HalfOpen -> probe success closes circuit.
	now = now.Add(10 * time.Second)
	if !cb.Allow(target) {
		t.Fatalf("expected Allow=true after second cooldown")
	}
	cb.RecordSuccess(target)
	if got := cb.State(target); got != StateClosed {
		t.Fatalf("state after successful probe = %v, want closed", got)
	}
	if !cb.Allow(target) {
		t.Fatalf("expected Allow=true after circuit closed")
	}
}

func TestCircuitBreaker_ConcurrentSafety(t *testing.T) {
	cb := New(Config{
		FailureThreshold:  5,
		Cooldown:          5 * time.Millisecond,
		HalfOpenMaxProbes: 2,
	})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			target := "http://upstream-a"
			if id%2 == 0 {
				target = "http://upstream-b"
			}
			for j := 0; j < 100; j++ {
				if cb.Allow(target) {
					if (id+j)%7 == 0 {
						cb.RecordFailure(target)
					} else {
						cb.RecordSuccess(target)
					}
				}
				_ = cb.State(target)
			}
		}(i)
	}
	wg.Wait()
}
