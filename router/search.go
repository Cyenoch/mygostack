package router

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// SearchCodec defines zero-reflection bidirectional query parameter encoding,
// decoding, and equality comparison for typed search state S. Equal should
// compare every decoded field. Use ComparableSearchCodec for comparable S.
// A nil Equal wakes readers on every location change.
type SearchCodec[S any] struct {
	Decode func(q QueryReader) S
	Encode func(s S, w *QueryWriter)
	Equal  func(a, b S) bool
	fields []searchField[S]
	err    error
}

type searchField[S any] struct {
	key   string
	read  func(*S, QueryReader)
	write func(*S, *QueryWriter)
	equal func(*S, *S) bool
}

// Search starts a bidirectional schema. Projections must point to fields on a zero S.
func Search[S any]() SearchCodec[S] { return SearchCodec[S]{}.schema(nil) }

// Err returns any validation error recorded while building the search schema.
func (c SearchCodec[S]) Err() error { return c.err }

func (c SearchCodec[S]) schema(fields []searchField[S]) SearchCodec[S] {
	c.fields = fields
	c.Decode = func(q QueryReader) (s S) {
		for _, f := range fields {
			f.read(&s, q)
		}
		return
	}
	c.Encode = func(s S, w *QueryWriter) {
		for _, f := range fields {
			f.write(&s, w)
		}
	}
	c.Equal = func(a, b S) bool {
		for _, f := range fields {
			if !f.equal(&a, &b) {
				return false
			}
		}
		return true
	}
	return c
}

func (c SearchCodec[S]) field[T any](key string, proj func(*S) *T, read func(QueryReader) T, write func(*QueryWriter, T), equal func(T, T) bool) SearchCodec[S] {
	if c.err != nil {
		return c
	}
	if !validProjection(proj) {
		c.err = fmt.Errorf("router: search field %q requires a non-nil projection on a zero value", key)
		return c
	}
	if key == "" || slices.ContainsFunc(c.fields, func(f searchField[S]) bool { return f.key == key }) {
		c.err = fmt.Errorf("router: invalid or duplicate search field %q", key)
		return c
	}
	return c.schema(append(slices.Clip(c.fields), searchField[S]{key: key,
		read:  func(s *S, q QueryReader) { *proj(s) = read(q) },
		write: func(s *S, w *QueryWriter) { write(w, *proj(s)) },
		equal: func(a, b *S) bool { return equal(*proj(a), *proj(b)) },
	}))
}

func same[T comparable](a, b T) bool { return a == b }

// Str omits the default string.
func (c SearchCodec[S]) Str(key string, p func(*S) *string, def string) SearchCodec[S] {
	return c.field(key, p, func(q QueryReader) string { return q.String(key, def) }, func(w *QueryWriter, v string) { w.StringOmit(key, v, def) }, same[string])
}

// Enum uses the first allowed value as the default for missing or invalid input.
func (c SearchCodec[S]) Enum(key string, p func(*S) *string, allowed ...string) SearchCodec[S] {
	if len(allowed) == 0 {
		c.err = fmt.Errorf("router: enum %q requires allowed values", key)
		return c
	}
	allowed = slices.Clone(allowed)
	return c.field(key, p, func(q QueryReader) string { return q.Enum(key, allowed[0], allowed...) }, func(w *QueryWriter, v string) {
		if slices.Contains(allowed[1:], v) {
			w.StringOmit(key, v, allowed[0])
		}
	}, same[string])
}

// Int omits the default integer.
func (c SearchCodec[S]) Int(key string, p func(*S) *int, def int) SearchCodec[S] {
	return c.field(key, p, func(q QueryReader) int { return q.Int(key, def) }, func(w *QueryWriter, v int) { w.IntOmit(key, v, def) }, same[int])
}

// IntClamp clamps values in both directions and omits the default.
func (c SearchCodec[S]) IntClamp(key string, p func(*S) *int, def, lo, hi int) SearchCodec[S] {
	if def < lo || def > hi {
		c.err = fmt.Errorf("router: default outside range for %q", key)
		return c
	}
	return c.field(key, p, func(q QueryReader) int { return q.IntClamp(key, def, lo, hi) }, func(w *QueryWriter, v int) { w.IntOmit(key, max(lo, min(hi, v)), def) }, same[int])
}

// Bool omits the default boolean.
func (c SearchCodec[S]) Bool(key string, p func(*S) *bool, def bool) SearchCodec[S] {
	return c.field(key, p, func(q QueryReader) bool { return q.Bool(key, def) }, func(w *QueryWriter, v bool) { w.BoolOmit(key, v, def) }, same[bool])
}

// Strings preserves repeated keys in order and omits empty slices.
func (c SearchCodec[S]) Strings(key string, p func(*S) *[]string) SearchCodec[S] {
	return c.field(key, p, func(q QueryReader) []string { return q.Strings(key) }, func(w *QueryWriter, v []string) { w.Strings(key, v) }, slices.Equal[[]string])
}

// ComparableSearchCodec constructs a SearchCodec for comparable struct S
// using native == equality.
func ComparableSearchCodec[S comparable](
	decode func(q QueryReader) S,
	encode func(s S, w *QueryWriter),
) SearchCodec[S] {
	return SearchCodec[S]{
		Decode: decode,
		Encode: encode,
		Equal:  func(a, b S) bool { return a == b },
	}
}

// QueryReader provides safe, non-panicking typed query parameter accessors.
type QueryReader struct {
	values url.Values
}

// NewQueryReader wraps url.Values for typed reading.
func NewQueryReader(values url.Values) QueryReader {
	return QueryReader{values: values}
}

// Raw returns the underlying url.Values.
func (q QueryReader) Raw() url.Values {
	return q.values
}

// String returns the first value for key, or def if missing.
func (q QueryReader) String(key, def string) string {
	vs := q.values[key]
	if len(vs) == 0 {
		return def
	}
	return vs[0]
}

// Int parses the first value for key as an int, falling back to def on missing or invalid input.
func (q QueryReader) Int(key string, def int) int {
	vs := q.values[key]
	if len(vs) == 0 || vs[0] == "" {
		return def
	}
	v, err := strconv.Atoi(vs[0])
	if err != nil {
		return def
	}
	return v
}

// IntClamp parses key as an int and clamps it to [minVal, maxVal].
func (q QueryReader) IntClamp(key string, def, minVal, maxVal int) int {
	v := q.Int(key, def)
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

// Int64 parses the first value for key as an int64, falling back to def on missing or invalid input.
func (q QueryReader) Int64(key string, def int64) int64 {
	vs := q.values[key]
	if len(vs) == 0 || vs[0] == "" {
		return def
	}
	v, err := strconv.ParseInt(vs[0], 10, 64)
	if err != nil {
		return def
	}
	return v
}

// Int64Clamp parses key as an int64 and clamps it to [minVal, maxVal].
func (q QueryReader) Int64Clamp(key string, def, minVal, maxVal int64) int64 {
	v := q.Int64(key, def)
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

// Bool accepts 1, true, t, yes, 0, false, f and no, ignoring case.
func (q QueryReader) Bool(key string, def bool) bool {
	vs := q.values[key]
	if len(vs) == 0 || vs[0] == "" {
		return def
	}
	switch strings.ToLower(vs[0]) {
	case "1", "true", "t", "yes":
		return true
	case "0", "false", "f", "no":
		return false
	default:
		return def
	}
}

// Enum returns the first value for key if it is in allowed, otherwise def.
func (q QueryReader) Enum(key, def string, allowed ...string) string {
	vs := q.values[key]
	if len(vs) == 0 {
		return def
	}
	if slices.Contains(allowed, vs[0]) {
		return vs[0]
	}
	return def
}

// Strings returns a cloned slice of all values for key (preserving multi-value queries like ?tag=a&tag=b).
func (q QueryReader) Strings(key string) []string {
	vs := q.values[key]
	if len(vs) == 0 {
		return nil
	}
	return slices.Clone(vs)
}

// QueryWriter encodes typed search fields. Construct it with NewQueryWriter.
type QueryWriter struct {
	values url.Values
}

// NewQueryWriter constructs an empty QueryWriter.
func NewQueryWriter() *QueryWriter {
	return &QueryWriter{values: make(url.Values)}
}

// Raw returns the underlying url.Values.
func (w *QueryWriter) Raw() url.Values {
	return w.values
}

// Encode returns the URL-encoded query string.
func (w *QueryWriter) Encode() string {
	if len(w.values) == 0 {
		return ""
	}
	return w.values.Encode()
}

// String sets key to val.
func (w *QueryWriter) String(key, val string) {
	w.values.Set(key, val)
}

// StringOmit sets key to val unless val == omit.
func (w *QueryWriter) StringOmit(key, val, omit string) {
	if val == omit {
		return
	}
	w.values.Set(key, val)
}

// Int sets key to the base-10 representation of val.
func (w *QueryWriter) Int(key string, val int) {
	w.values.Set(key, strconv.Itoa(val))
}

// IntOmit sets key to val unless val == omit.
func (w *QueryWriter) IntOmit(key string, val, omit int) {
	if val == omit {
		return
	}
	w.values.Set(key, strconv.Itoa(val))
}

// Int64 sets key to the base-10 representation of val.
func (w *QueryWriter) Int64(key string, val int64) {
	w.values.Set(key, strconv.FormatInt(val, 10))
}

// Int64Omit sets key to val unless val == omit.
func (w *QueryWriter) Int64Omit(key string, val, omit int64) {
	if val == omit {
		return
	}
	w.values.Set(key, strconv.FormatInt(val, 10))
}

// Bool sets key to "true" or "false".
func (w *QueryWriter) Bool(key string, val bool) {
	w.values.Set(key, strconv.FormatBool(val))
}

// BoolOmit sets key to val unless val == omit.
func (w *QueryWriter) BoolOmit(key string, val, omit bool) {
	if val == omit {
		return
	}
	w.values.Set(key, strconv.FormatBool(val))
}

// Strings sets all values for key (preserving multi-value queries). Empty slices are omitted.
func (w *QueryWriter) Strings(key string, vals []string) {
	if len(vals) == 0 {
		return
	}
	w.values[key] = slices.Clone(vals)
}
