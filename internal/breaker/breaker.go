package breaker

import (
	"sync"
	"time"
)

// State represents the three circuit breaker states for an upstream target.
type State int

const (
	StateClosed State = iota
	StateOpen
	StateHalfOpen
)

// String returns a human-readable state name.
func (s State) String() string {
	switch s {
	case StateClosed:
		return "closed"
	case StateOpen:
		return "open"
	case StateHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

// Config controls circuit breaker thresholds and cooldown behavior.
type Config struct {
	FailureThreshold  int
	Cooldown          time.Duration
	HalfOpenMaxProbes int
	Now               func() time.Time
}

type targetState struct {
	state               State
	consecutiveFailures int
	openedAt            time.Time
	inFlightProbes      int
	probeSuccesses      int
}

// CircuitBreaker tracks per-upstream health using a Closed / Open / Half-Open state machine.
type CircuitBreaker struct {
	mu      sync.Mutex
	cfg     Config
	entries map[string]*targetState
}

// New creates a CircuitBreaker with sensible defaults for omitted config fields.
func New(cfg Config) *CircuitBreaker {
	if cfg.FailureThreshold <= 0 {
		cfg.FailureThreshold = 3
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 15 * time.Second
	}
	if cfg.HalfOpenMaxProbes <= 0 {
		cfg.HalfOpenMaxProbes = 1
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &CircuitBreaker{
		cfg:     cfg,
		entries: make(map[string]*targetState),
	}
}

func (cb *CircuitBreaker) getOrCreateLocked(target string) *targetState {
	st, ok := cb.entries[target]
	if !ok {
		st = &targetState{state: StateClosed}
		cb.entries[target] = st
	}
	return st
}

// Allow reports whether a request to target may proceed, transitioning Open -> HalfOpen after Cooldown.
func (cb *CircuitBreaker) Allow(target string) bool {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	st := cb.getOrCreateLocked(target)
	now := cb.cfg.Now()

	switch st.state {
	case StateClosed:
		return true
	case StateOpen:
		if now.Sub(st.openedAt) < cb.cfg.Cooldown {
			return false
		}
		st.state = StateHalfOpen
		st.inFlightProbes = 1
		st.probeSuccesses = 0
		return true
	case StateHalfOpen:
		if st.inFlightProbes+st.probeSuccesses >= cb.cfg.HalfOpenMaxProbes {
			return false
		}
		st.inFlightProbes++
		return true
	default:
		return false
	}
}

// RecordSuccess marks a successful upstream response for target.
func (cb *CircuitBreaker) RecordSuccess(target string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	st := cb.getOrCreateLocked(target)
	switch st.state {
	case StateClosed:
		st.consecutiveFailures = 0
	case StateHalfOpen:
		if st.inFlightProbes > 0 {
			st.inFlightProbes--
		}
		st.probeSuccesses++
		if st.probeSuccesses >= cb.cfg.HalfOpenMaxProbes {
			st.state = StateClosed
			st.consecutiveFailures = 0
			st.inFlightProbes = 0
			st.probeSuccesses = 0
		}
	case StateOpen:
		// Ignore stale in-flight successes while the circuit is open.
	}
}

// RecordFailure marks an upstream failure (429/5xx/transport error) for target.
func (cb *CircuitBreaker) RecordFailure(target string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	st := cb.getOrCreateLocked(target)
	now := cb.cfg.Now()

	switch st.state {
	case StateClosed:
		st.consecutiveFailures++
		if st.consecutiveFailures >= cb.cfg.FailureThreshold {
			st.state = StateOpen
			st.openedAt = now
			st.inFlightProbes = 0
			st.probeSuccesses = 0
		}
	case StateHalfOpen:
		st.state = StateOpen
		st.openedAt = now
		st.inFlightProbes = 0
		st.probeSuccesses = 0
	case StateOpen:
		// Keep original openedAt so concurrent stale failures do not extend cooldown indefinitely.
	}
}

// State returns the effective current state for target.
func (cb *CircuitBreaker) State(target string) State {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	st, ok := cb.entries[target]
	if !ok {
		return StateClosed
	}
	if st.state == StateOpen && cb.cfg.Now().Sub(st.openedAt) >= cb.cfg.Cooldown {
		return StateHalfOpen
	}
	return st.state
}
