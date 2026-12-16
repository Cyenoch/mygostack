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
	Decode      func(q QueryReader) S
	Encode      func(s S, w *QueryWriter)
	Equal       func(a, b S) bool
	fields      []searchField[S]
	transforms  []func(S) S
	baseDecode  func(q QueryReader) S
	baseEncode  func(s S, w *QueryWriter)
	writerOpts  QueryWriterOptions
	schemaBuilt bool
	err         error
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
	c.schemaBuilt = true
	transforms := c.transforms
	c.Decode = func(q QueryReader) (s S) {
		for _, f := range fields {
			f.read(&s, q)
		}
		for _, fn := range transforms {
			s = fn(s)
		}
		return
	}
	c.Encode = func(s S, w *QueryWriter) {
		for _, fn := range transforms {
			s = fn(s)
		}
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
	return c.strField(key, p, def, nil)
}

// StrNorm behaves like Str and applies norm to both decoded and encoded values
// before omitting default def.
func (c SearchCodec[S]) StrNorm(key string, p func(*S) *string, def string, norm func(string) string) SearchCodec[S] {
	if c.err != nil {
		return c
	}
	if norm == nil {
		c.err = fmt.Errorf("router: nil normalizer for search field %q", key)
		return c
	}
	return c.strField(key, p, def, norm)
}

func (c SearchCodec[S]) strField(key string, p func(*S) *string, def string, norm func(string) string) SearchCodec[S] {
	return c.field(key, p,
		func(q QueryReader) string {
			v := q.String(key, def)
			if norm != nil {
				v = norm(v)
			}
			return v
		},
		func(w *QueryWriter, v string) {
			if norm != nil {
				v = norm(v)
			}
			w.StringOmit(key, v, def)
		},
		same[string])
}

// StrCSV encodes and decodes a canonical comma-separated string field,
// omitting empty values.
func (c SearchCodec[S]) StrCSV(key string, p func(*S) *string, opts ...CSVOptions) SearchCodec[S] {
	if c.err != nil {
		return c
	}
	if len(opts) > 1 {
		c.err = fmt.Errorf("router: expected at most one CSVOptions for search field %q", key)
		return c
	}
	o := csvOpt(opts)
	return c.field(key, p,
		func(q QueryReader) string { return strings.Join(q.csvOpt(key, o), ",") },
		func(w *QueryWriter, v string) {
			if v == "" {
				return
			}
			w.csvOpt(key, []string{v}, o)
		},
		same[string])
}

// StringsCSV encodes and decodes a comma-separated string slice field,
// omitting empty slices.
func (c SearchCodec[S]) StringsCSV(key string, p func(*S) *[]string, opts ...CSVOptions) SearchCodec[S] {
	if c.err != nil {
		return c
	}
	if len(opts) > 1 {
		c.err = fmt.Errorf("router: expected at most one CSVOptions for search field %q", key)
		return c
	}
	o := csvOpt(opts)
	return c.field(key, p,
		func(q QueryReader) []string { return q.csvOpt(key, o) },
		func(w *QueryWriter, v []string) { w.csvOpt(key, v, o) },
		slices.Equal[[]string])
}

// Transform applies fn after decoding and before encoding without overriding
// codec.Decode manually.
func (c SearchCodec[S]) Transform(fn func(S) S) SearchCodec[S] {
	if c.err != nil {
		return c
	}
	if fn == nil {
		c.err = fmt.Errorf("router: nil transform")
		return c
	}
	if !c.schemaBuilt && len(c.transforms) == 0 {
		c.baseDecode, c.baseEncode = c.Decode, c.Encode
	}
	c.transforms = append(slices.Clip(c.transforms), fn)
	if c.schemaBuilt {
		return c.schema(c.fields)
	}
	transforms := c.transforms
	baseDec, baseEnc := c.baseDecode, c.baseEncode
	if baseDec != nil {
		c.Decode = func(q QueryReader) S {
			s := baseDec(q)
			for _, t := range transforms {
				s = t(s)
			}
			return s
		}
	}
	if baseEnc != nil {
		c.Encode = func(s S, w *QueryWriter) {
			for _, t := range transforms {
				s = t(s)
			}
			baseEnc(s, w)
		}
	}
	return c
}

// WithWriterOptions attaches QueryWriterOptions used by EncodeQuery, RouteDef.To,
// and Context.UpdateSearch.
func (c SearchCodec[S]) WithWriterOptions(opts QueryWriterOptions) SearchCodec[S] {
	if c.err != nil {
		return c
	}
	c.writerOpts = opts
	return c
}

// EncodeQuery encodes s into a query string using c's configured QueryWriterOptions.
func (c SearchCodec[S]) EncodeQuery(s S) string {
	if c.Encode == nil {
		return ""
	}
	w := NewQueryWriter(c.writerOpts)
	c.Encode(s, w)
	return w.Encode()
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

// CSVOptions configures comma-separated query parameter parsing and formatting.
type CSVOptions struct {
	// Trim trims leading and trailing Unicode whitespace around each item
	// before empty-item removal, Filter, sorting, and deduplication.
	Trim bool
	// Sort sorts items in ascending lexicographical order.
	Sort bool
	// Dedupe removes duplicate items. When Sort is false, the first occurrence
	// of each item is preserved.
	Dedupe bool
	// Filter optionally validates each item after trimming; items returning
	// false are dropped.
	Filter func(string) bool
}

func csvOpt(opts []CSVOptions) CSVOptions {
	if len(opts) > 1 {
		panic("router: expected at most one CSVOptions")
	}
	if len(opts) == 1 {
		return opts[0]
	}
	return CSVOptions{}
}

func parseCSVList(vals []string, o CSVOptions) []string {
	if len(vals) == 0 {
		return nil
	}
	var out []string
	for _, raw := range vals {
		if raw == "" {
			continue
		}
		for item := range strings.SplitSeq(raw, ",") {
			if o.Trim {
				item = strings.TrimSpace(item)
			}
			if item == "" || (o.Filter != nil && !o.Filter(item)) {
				continue
			}
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return nil
	}
	if o.Sort {
		slices.Sort(out)
		if o.Dedupe {
			out = slices.Compact(out)
		}
		return out
	}
	if o.Dedupe && len(out) > 1 {
		seen := make(map[string]struct{}, len(out))
		w := 0
		for _, item := range out {
			if _, dup := seen[item]; dup {
				continue
			}
			seen[item] = struct{}{}
			out[w] = item
			w++
		}
		out = out[:w]
	}
	return out
}

// Strings returns a cloned slice of all values for key (preserving multi-value queries like ?tag=a&tag=b).
func (q QueryReader) Strings(key string) []string {
	vs := q.values[key]
	if len(vs) == 0 {
		return nil
	}
	return slices.Clone(vs)
}

// CSV parses comma-separated values across all query entries for key,
// dropping empty items and applying opts.
func (q QueryReader) CSV(key string, opts ...CSVOptions) []string {
	return q.csvOpt(key, csvOpt(opts))
}

func (q QueryReader) csvOpt(key string, o CSVOptions) []string {
	return parseCSVList(q.values[key], o)
}

// QueryWriterOptions configures QueryWriter.Encode output.
type QueryWriterOptions struct {
	// PreserveOrder emits keys in declaration/first-insertion order instead of
	// sorting keys alphabetically.
	PreserveOrder bool
	// SafeChars lists extra ASCII characters (such as ",") to leave unescaped
	// in encoded query values instead of percent-encoding them. Structural
	// delimiters ('&', '=', '#', '%', '?', '+', ';', '<', '>', '"', '\'',
	// '`', '\\'), whitespace, control characters, and non-ASCII bytes are
	// always escaped regardless.
	SafeChars string
}

// QueryWriter encodes typed search fields. Construct it with NewQueryWriter.
type QueryWriter struct {
	values     url.Values
	opts       QueryWriterOptions
	order      []string
	safeMask   [2]uint64
	hasSafe    bool
	rawExposed bool
}

// NewQueryWriter constructs an empty QueryWriter with optional encoding settings.
func NewQueryWriter(opts ...QueryWriterOptions) *QueryWriter {
	if len(opts) > 1 {
		panic("router: expected at most one QueryWriterOptions")
	}
	w := &QueryWriter{values: make(url.Values)}
	if len(opts) == 1 {
		w.opts = opts[0]
		w.safeMask, w.hasSafe = buildSafeMask(opts[0].SafeChars)
	}
	return w
}

// Raw returns the underlying url.Values.
func (w *QueryWriter) Raw() url.Values {
	w.rawExposed = true
	return w.values
}

func (w *QueryWriter) pruneDeletedOrder() {
	if !w.rawExposed || len(w.order) == 0 {
		return
	}
	w.order = slices.DeleteFunc(w.order, func(k string) bool { return len(w.values[k]) == 0 })
}

func (w *QueryWriter) recordKey(key string) {
	if !w.opts.PreserveOrder {
		return
	}
	w.pruneDeletedOrder()
	if !slices.Contains(w.order, key) {
		w.order = append(w.order, key)
	}
}

func (w *QueryWriter) set(key, val string) {
	w.recordKey(key)
	w.values.Set(key, val)
}

// Encode returns the URL-encoded query string.
func (w *QueryWriter) Encode() string {
	if w.opts.PreserveOrder {
		w.pruneDeletedOrder()
	}
	if len(w.values) == 0 {
		return ""
	}
	if !w.opts.PreserveOrder && !w.hasSafe {
		return w.values.Encode()
	}
	var b strings.Builder
	wrote := false
	writeKey := func(k string, vs []string) {
		if len(vs) == 0 {
			return
		}
		ek := url.QueryEscape(k)
		for _, v := range vs {
			if wrote {
				b.WriteByte('&')
			}
			wrote = true
			b.WriteString(ek)
			b.WriteByte('=')
			writeEscapedQueryValue(&b, v, w.safeMask, w.hasSafe)
		}
	}
	if w.opts.PreserveOrder {
		matched := 0
		for _, k := range w.order {
			if vs, ok := w.values[k]; ok {
				matched++
				writeKey(k, vs)
			}
		}
		if matched < len(w.values) {
			var extra []string
			for k := range w.values {
				if !slices.Contains(w.order, k) {
					extra = append(extra, k)
				}
			}
			slices.Sort(extra)
			for _, k := range extra {
				writeKey(k, w.values[k])
			}
		}
		return b.String()
	}
	keys := make([]string, 0, len(w.values))
	for k := range w.values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		writeKey(k, w.values[k])
	}
	return b.String()
}

const upperHex = "0123456789ABCDEF"

func isQueryUnreserved(b byte) bool {
	return b >= 'A' && b <= 'Z' ||
		b >= 'a' && b <= 'z' ||
		b >= '0' && b <= '9' ||
		b == '-' || b == '_' || b == '.' || b == '~'
}

func buildSafeMask(safe string) (mask [2]uint64, hasAny bool) {
	for i := range len(safe) {
		b := safe[i]
		if b <= 0x20 || b >= 0x7f || isQueryUnreserved(b) {
			continue
		}
		switch b {
		case '&', '=', '#', '%', '?', '+', ';', '<', '>', '"', '\'', '`', '\\':
			continue
		}
		mask[b>>6] |= 1 << (b & 63)
		hasAny = true
	}
	return mask, hasAny
}

func isSafeASCII(b byte, mask [2]uint64) bool {
	return b < 128 && mask[b>>6]&(1<<(b&63)) != 0
}

func writeEscapedQueryValue(b *strings.Builder, s string, safeMask [2]uint64, hasSafe bool) {
	if !hasSafe {
		b.WriteString(url.QueryEscape(s))
		return
	}
	needCustom := false
	for i := range len(s) {
		if isSafeASCII(s[i], safeMask) {
			needCustom = true
			break
		}
	}
	if !needCustom {
		b.WriteString(url.QueryEscape(s))
		return
	}
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		switch {
		case c == ' ':
			b.WriteByte('+')
		case isQueryUnreserved(c) || isSafeASCII(c, safeMask):
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(upperHex[c>>4])
			b.WriteByte(upperHex[c&0x0F])
		}
	}
}

// String sets key to val.
func (w *QueryWriter) String(key, val string) {
	w.set(key, val)
}

// StringOmit sets key to val unless val == omit.
func (w *QueryWriter) StringOmit(key, val, omit string) {
	if val == omit {
		return
	}
	w.set(key, val)
}

// Int sets key to the base-10 representation of val.
func (w *QueryWriter) Int(key string, val int) {
	w.set(key, strconv.Itoa(val))
}

// IntOmit sets key to val unless val == omit.
func (w *QueryWriter) IntOmit(key string, val, omit int) {
	if val == omit {
		return
	}
	w.set(key, strconv.Itoa(val))
}

// Int64 sets key to the base-10 representation of val.
func (w *QueryWriter) Int64(key string, val int64) {
	w.set(key, strconv.FormatInt(val, 10))
}

// Int64Omit sets key to val unless val == omit.
func (w *QueryWriter) Int64Omit(key string, val, omit int64) {
	if val == omit {
		return
	}
	w.set(key, strconv.FormatInt(val, 10))
}

// Bool sets key to "true" or "false".
func (w *QueryWriter) Bool(key string, val bool) {
	w.set(key, strconv.FormatBool(val))
}

// BoolOmit sets key to val unless val == omit.
func (w *QueryWriter) BoolOmit(key string, val, omit bool) {
	if val == omit {
		return
	}
	w.set(key, strconv.FormatBool(val))
}

// Strings sets all values for key (preserving multi-value queries). Empty slices are omitted.
func (w *QueryWriter) Strings(key string, vals []string) {
	if len(vals) == 0 {
		return
	}
	w.recordKey(key)
	w.values[key] = slices.Clone(vals)
}

// CSV formats vals as a single comma-separated value after applying opts.
// Empty results are omitted.
func (w *QueryWriter) CSV(key string, vals []string, opts ...CSVOptions) {
	w.csvOpt(key, vals, csvOpt(opts))
}

func (w *QueryWriter) csvOpt(key string, vals []string, o CSVOptions) {
	norm := parseCSVList(vals, o)
	if len(norm) == 0 {
		return
	}
	w.set(key, strings.Join(norm, ","))
}
