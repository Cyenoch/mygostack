package db

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// MaxRecordSize limits the encoded envelope of a small, non-sensitive preference.
const MaxRecordSize = 4 << 20

type record struct {
	Schema   int    `json:"schema"`
	Revision uint64 `json:"revision"`
	Writer   string `json:"writer"`
	Payload  []byte `json:"payload"`
	Checksum string `json:"checksum"`
}

func (r record) checksum() string {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%d:%d:%s:", r.Schema, r.Revision, len(r.Writer), r.Writer)
	h.Write(r.Payload)
	return fmt.Sprintf("%x", h.Sum(nil))
}
func (r record) encode() ([]byte, error) {
	r.Checksum = r.checksum()
	data, err := json.Marshal(r)
	if len(data) > MaxRecordSize {
		return nil, errors.New("db: record too large")
	}
	return data, err
}

type format struct {
	schema   int
	migrate  func(int, []byte) ([]byte, error)
	validate func([]byte) error
}

func (f format) read(data []byte) (r record, migrated bool, err error) {
	if data == nil {
		return r, false, nil
	}
	if len(data) > MaxRecordSize {
		return r, false, errors.New("db: record too large")
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return r, false, err
	}
	if r.Schema < 1 || r.Revision == 0 || r.Writer == "" || r.Checksum != r.checksum() {
		return r, false, errors.New("db: invalid record or checksum")
	}
	if r.Schema > f.schema {
		return r, false, fmt.Errorf("db: unsupported schema %d", r.Schema)
	}
	for r.Schema < f.schema {
		if f.migrate == nil {
			return r, false, errors.New("db: migration required")
		}
		r.Payload, err = f.migrate(r.Schema, r.Payload)
		if err != nil {
			return r, false, fmt.Errorf("migrate schema %d: %w", r.Schema, err)
		}
		r.Schema++
		migrated = true
	}
	return r, migrated, f.validate(r.Payload)
}

type options[T any] struct {
	format
	equal  func(T, T) bool
	encode func(T) ([]byte, error)
	decode func([]byte) (T, error)
	delay  time.Duration
}

// Option configures a preference. Bind each key with the same type and schema.
type Option[T any] func(*options[T])

// Equal controls signal equality. Values must be immutable snapshots.
func Equal[T any](equal func(T, T) bool) Option[T] { return func(o *options[T]) { o.equal = equal } }

// Codec replaces JSON. Functions must be deterministic, concurrency-safe and
// treat input bytes as immutable. Decode also validates incoming values.
func Codec[T any](encode func(T) ([]byte, error), decode func([]byte) (T, error)) Option[T] {
	return func(o *options[T]) { o.encode = encode; o.decode = decode }
}

// Migrate advances one schema at a time from the stored version to target.
// New records default to schema 1. Use nil for step to reject older versions.
func Migrate[T any](target int, step func(from int, payload []byte) ([]byte, error)) Option[T] {
	if target < 1 {
		panic("db: schema must be positive")
	}
	return func(o *options[T]) { o.schema = target; o.migrate = step }
}

// Debounce delays writes until the last change settles, up to four intervals.
func Debounce[T any](delay time.Duration) Option[T] { return func(o *options[T]) { o.delay = delay } }

func configure[T any](opts []Option[T]) options[T] {
	o := options[T]{
		format: format{schema: 1},
		encode: func(v T) ([]byte, error) { return json.Marshal(v) },
		decode: func(p []byte) (T, error) {
			var v T
			err := json.Unmarshal(p, &v)
			return v, err
		},
	}
	for _, apply := range opts {
		apply(&o)
	}
	o.validate = func(p []byte) error { _, err := o.decode(p); return err }
	if o.equal == nil {
		o.equal = func(a, b T) bool {
			x, err := o.encode(a)
			if err != nil {
				return false
			}
			y, err := o.encode(b)
			return err == nil && bytes.Equal(x, y)
		}
	}
	return o
}
