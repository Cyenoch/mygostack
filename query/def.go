package query

import (
	"context"
	"math"
	"time"
)

// RetryPolicy decides whether a failed fetch should retry and after what delay.
// attempt starts at 1 for the first failure.
type RetryPolicy func(attempt int, err error) (delay time.Duration, retry bool)

// ExponentialBackoff returns a RetryPolicy retrying up to maxAttempts times with
// exponential delay capped at maxDelay.
func ExponentialBackoff(maxAttempts int, base, maxDelay time.Duration) RetryPolicy {
	if maxDelay <= 0 {
		maxDelay = math.MaxInt64
	}
	return func(attempt int, _ error) (time.Duration, bool) {
		if attempt > maxAttempts || attempt < 1 {
			return 0, false
		}
		if base > maxDelay>>(attempt-1) {
			return maxDelay, true
		}
		return max(base, 0) << (attempt - 1), true
	}
}

// NoRetry disables automatic fetch retries.
func NoRetry() RetryPolicy {
	return func(int, error) (time.Duration, bool) { return 0, false }
}

// Spec configures a query family. Non-positive StaleTime and GCTime inherit
// the client defaults. A family cannot override either default with zero.
type Spec[K comparable, V any] struct {
	// Name is an optional debug/diagnostic label (never used for cache hashing).
	Name string
	// StaleTime is how long fetched data remains fresh before needing SWR refresh.
	StaleTime time.Duration
	// GCTime is how long an unobserved entry remains cached before eviction.
	GCTime time.Duration
	// Retry overrides the client's DefaultRetry policy for this query definition.
	Retry RetryPolicy
	// Equal compares cached values to suppress redundant reactive notifications.
	// When nil, updates wake subscribers unconditionally via write versions without reflection.
	Equal func(a, b V) bool
	// Tags derives typed invalidation tags for key k.
	Tags func(k K) []Tag
	// Fetch runs on a worker. Published values and their backing storage are read-only.
	Fetch func(ctx context.Context, k K) (V, error)
}

// QueryDef identifies a query family by pointer. A copy is a distinct family.
// The zero value supports SetData and GetData without a fetch function.
type QueryDef[K comparable, V any] struct {
	spec        Spec[K, V]
	placeholder Placeholder[V]
}

// Define creates a query family. Reuse the returned pointer across calls.
func Define[K comparable, V any](spec Spec[K, V]) *QueryDef[K, V] {
	return &QueryDef[K, V]{spec: spec}
}

// WithPlaceholder returns a new query family with a default UI-thread fallback.
// Keep the returned pointer, e.g. notes := Define(spec).WithPlaceholder(fn).
// A subscription can override the fallback with WithPlaceholder, including nil.
func (d QueryDef[K, V]) WithPlaceholder(fn func() V) *QueryDef[K, V] {
	d.placeholder = fn
	return &d
}

// Name returns the debug name of this query definition.
func (d *QueryDef[K, V]) Name() string { return d.spec.Name }

// Status represents the coarse data availability state of a query.
type Status uint8

const (
	StatusPending Status = iota
	StatusSuccess
	StatusError
)

func (s Status) String() string {
	switch s {
	case StatusPending:
		return "Pending"
	case StatusSuccess:
		return "Success"
	case StatusError:
		return "Error"
	default:
		return "Unknown"
	}
}

// FetchStatus represents the background network execution axis.
type FetchStatus uint8

const (
	FetchIdle FetchStatus = iota
	FetchFetching
	FetchPaused
)

func (f FetchStatus) String() string {
	switch f {
	case FetchIdle:
		return "Idle"
	case FetchFetching:
		return "Fetching"
	case FetchPaused:
		return "Paused"
	default:
		return "Unknown"
	}
}

// Phase is the exhaustive 6-state discriminated lifecycle for query views.
type Phase uint8

const (
	// PhaseLoading includes idle waits for dependencies. Check FetchStatus for activity.
	PhaseLoading Phase = iota
	// PhasePlaceholder means placeholder/previous data is shown while loading a new key.
	PhasePlaceholder
	// PhaseReady means real data for the current key is available and idle.
	PhaseReady
	// PhaseRefreshing means real data is shown during a running or paused refresh.
	PhaseRefreshing
	// PhaseError means no data is available and the latest fetch failed.
	PhaseError
	// PhaseStaleError means stale data remains visible while a background refresh failed.
	PhaseStaleError
)

func (p Phase) String() string {
	switch p {
	case PhaseLoading:
		return "Loading"
	case PhasePlaceholder:
		return "Placeholder"
	case PhaseReady:
		return "Ready"
	case PhaseRefreshing:
		return "Refreshing"
	case PhaseError:
		return "Error"
	case PhaseStaleError:
		return "StaleError"
	default:
		return "Unknown"
	}
}

func computePhase(hasData, isPlaceholder bool, fetch FetchStatus, err error) Phase {
	if !hasData {
		if err != nil && fetch == FetchIdle {
			return PhaseError
		}
		return PhaseLoading
	}
	if isPlaceholder {
		if err != nil && fetch == FetchIdle {
			return PhaseStaleError
		}
		return PhasePlaceholder
	}
	if fetch == FetchFetching || fetch == FetchPaused {
		return PhaseRefreshing
	}
	if err != nil {
		return PhaseStaleError
	}
	return PhaseReady
}
