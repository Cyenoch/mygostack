package history

import (
	"errors"
	"time"

	"github.com/egoist/mygo/ui"
)

const defaultLimit = 100

var (
	// ErrReentrant is returned when a history mutation is invoked re-entrantly
	// while an undo, redo, commit, or command callback is already running.
	ErrReentrant = errors.New("history: re-entrant mutation during undo/redo/commit")

	// ErrNilCommand is returned when a nil Command is passed to Execute or Record.
	ErrNilCommand = errors.New("history: nil command")
)

// Clock provides timestamps for merge-window coalescing.
// *ui.Context satisfies Clock directly via (*ui.Context).Now().
type Clock interface {
	Now() time.Time
}

type config struct {
	limit       int
	mergeWindow time.Duration
	clock       Clock
}

func defaultConfig() config {
	return config{
		limit: defaultLimit,
	}
}

func applyOptions(opts []Option) config {
	cfg := defaultConfig()
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}

type reader[T any] struct {
	ui.Reader[T]
}

// Option configures a Stack or Commands history instance.
type Option func(*config)

// WithLimit sets the maximum number of undoable entries retained.
// Default is 100. Values <= 0 disable capacity eviction (unlimited).
func WithLimit(maxEntries int) Option {
	return func(c *config) {
		c.limit = maxEntries
	}
}

// WithMergeWindow enables coalescing consecutive edits with the same merge key
// within d. Default is 0 (disabled). Non-positive durations disable merging.
func WithMergeWindow(d time.Duration) Option {
	return func(c *config) {
		if d < 0 {
			d = 0
		}
		c.mergeWindow = d
	}
}

// WithClock sets the time source used for merge-window coalescing.
// Default is wall clock time.Now; pass ui.Current() inside UI views.
func WithClock(clock Clock) Option {
	return func(c *config) {
		c.clock = clock
	}
}

type pushConfig struct {
	label    string
	mergeKey string
}

// PushOption configures a single Stack.Push or Stack.Update entry.
type PushOption func(*pushConfig)

// WithLabel attaches a human-readable label to the history entry for Meta.
func WithLabel(label string) PushOption {
	return func(c *pushConfig) {
		c.label = label
	}
}

// WithMergeKey enables coalescing with the immediately preceding entry when
// both share the same non-empty key within the configured merge window.
func WithMergeKey(key string) PushOption {
	return func(c *pushConfig) {
		c.mergeKey = key
	}
}

// Meta is a single atomic comparable snapshot of history navigation state,
// avoiding multi-signal tearing across CanUndo, CanRedo, Dirty, and labels.
type Meta struct {
	CanUndo   bool
	CanRedo   bool
	Dirty     bool
	UndoLabel string
	RedoLabel string
	Len       int // total entries in the history timeline
	Index     int // current cursor (0 = initial baseline)
}

type phase uint8

const (
	phaseIdle phase = iota
	phaseApplying
	phaseTransaction
)

type historyCore struct {
	cfg          config
	nextRev      uint64
	savedRev     uint64
	lastMergeRev uint64
	phase        phase

	meta    *ui.Signal[Meta]
	dirty   *ui.Signal[bool]
	canUndo *ui.Signal[bool]
	canRedo *ui.Signal[bool]
}

func newHistoryCore(cfg config) historyCore {
	return historyCore{
		cfg:      cfg,
		nextRev:  1,
		savedRev: 1,
		meta:     ui.NewSignal(Meta{}),
		dirty:    ui.NewSignal(false),
		canUndo:  ui.NewSignal(false),
		canRedo:  ui.NewSignal(false),
	}
}

func (c *historyCore) now() time.Time {
	if c.cfg.clock != nil {
		return c.cfg.clock.Now()
	}
	return time.Now()
}

func (c *historyCore) withinMergeWindow(prevAt, now time.Time) bool {
	if c.cfg.mergeWindow <= 0 || now.Before(prevAt) {
		return false
	}
	return now.Sub(prevAt) < c.cfg.mergeWindow
}

func (c *historyCore) allocRev() uint64 {
	c.nextRev++
	return c.nextRev
}

func (c *historyCore) sync(m Meta) {
	c.meta.Set(m)
	c.dirty.Set(m.Dirty)
	c.canUndo.Set(m.CanUndo)
	c.canRedo.Set(m.CanRedo)
}
