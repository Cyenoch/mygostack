package query

import (
	"context"
	"reflect"
	"sync/atomic"
	"time"
)

var nextDefID atomic.Uint64

// RetryPolicy decides whether a failed fetch should retry and after what delay.
// attempt starts at 1 for the first failure.
type RetryPolicy func(attempt int, err error) (delay time.Duration, retry bool)

// ExponentialBackoff returns a RetryPolicy retrying up to maxAttempts times with
// exponential delay capped at maxDelay.
func ExponentialBackoff(maxAttempts int, base, maxDelay time.Duration) RetryPolicy {
	return func(attempt int, _ error) (time.Duration, bool) {
		if attempt > maxAttempts || maxAttempts <= 0 {
			return 0, false
		}
		d := base << min(attempt-1, 30)
		if maxDelay > 0 && d > maxDelay {
			d = maxDelay
		}
		return d, true
	}
}

// NoRetry disables automatic fetch retries.
func NoRetry() RetryPolicy {
	return func(int, error) (time.Duration, bool) { return 0, false }
}

// Spec configures a strongly-typed QueryDef[K, V].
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
	// If nil and V is comparable, == is used automatically.
	Equal func(a, b V) bool
	// Tags derives typed invalidation tags for key k.
	Tags func(k K) []Tag
	// Fetch loads data for key k.
	Fetch func(ctx context.Context, k K) (V, error)
}

// QueryDef is the typed, immutable definition of a query family.
type QueryDef[K comparable, V any] struct {
	id    uint64
	spec  Spec[K, V]
	equal func(a, b V) bool
}

// Define creates a QueryDef[K, V] from Spec[K, V].
func Define[K comparable, V any](spec Spec[K, V]) *QueryDef[K, V] {
	eq := spec.Equal
	if eq == nil && reflect.TypeFor[V]().Comparable() {
		eq = func(a, b V) bool { return any(a) == any(b) }
	}
	return &QueryDef[K, V]{
		id:    nextDefID.Add(1),
		spec:  spec,
		equal: eq,
	}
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
	// PhaseLoading means no data is available and a fetch (or paused wait) is active.
	PhaseLoading Phase = iota
	// PhasePlaceholder means placeholder/previous data is shown while loading a new key.
	PhasePlaceholder
	// PhaseReady means real data for the current key is available and idle.
	PhaseReady
	// PhaseRefreshing means real data is shown while a background SWR refresh is running.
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
