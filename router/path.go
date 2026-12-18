package router

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

// ErrInvalidParam indicates a URL path segment failed typed parameter decoding.
var ErrInvalidParam = errors.New("router: invalid path parameter")

// NoParams is used by routes that take no path parameters.
type NoParams struct{}

// NoSearch is used by routes that take no search parameters.
type NoSearch struct{}

type segKind uint8

const (
	segLiteral segKind = iota
	segParam
	segRest
)

type segmentSpec[P any] struct {
	kind   segKind
	name   string // literal value for segLiteral; param name for segParam/segRest
	decode func(p *P, raw string) error
	encode func(p P) string
}

// PathBuilder declaratively constructs typed path segments for parameter type P
// with zero reflection and zero regex.
type PathBuilder[P any] struct {
	segments []segmentSpec[P]
	err      error
}

// Err returns any validation error recorded while building the path.
func (b PathBuilder[P]) Err() error { return b.err }

// Path starts a typed path builder. Projections must point to fields on a zero P.
func Path[P any]() PathBuilder[P] {
	return PathBuilder[P]{}
}

func identityProj[T any](p *T) *T { return p }

func decodeString(raw string) (string, error) { return raw, nil }
func encodeString(v string) string            { return v }

func decodeInt(name string) func(string) (int, error) {
	return func(raw string) (int, error) {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return 0, fmt.Errorf("%w: %q=%q: %w", ErrInvalidParam, name, raw, err)
		}
		return v, nil
	}
}

func decodeInt64(name string) func(string) (int64, error) {
	return func(raw string) (int64, error) {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%w: %q=%q: %w", ErrInvalidParam, name, raw, err)
		}
		return v, nil
	}
}

// StringPath constructs a single-parameter PathBuilder[string] from a pattern
// containing static literals and exactly one :name/{name} parameter or trailing
// *name/{name...} rest segment (for example "/users/:slug" or "/files/*path").
func StringPath(pattern string) PathBuilder[string] {
	return parseSingleParamPattern(pattern, true, func(b PathBuilder[string], name string, isRest bool) PathBuilder[string] {
		if isRest {
			return b.Rest(name, identityProj[string])
		}
		return b.Str(name, identityProj[string])
	})
}

// IntPath constructs a single-parameter PathBuilder[int] from a pattern
// containing static literals and exactly one :name or {name} parameter
// (for example "/notes/:id").
func IntPath(pattern string) PathBuilder[int] {
	return parseSingleParamPattern(pattern, false, func(b PathBuilder[int], name string, _ bool) PathBuilder[int] {
		return b.Int(name, identityProj[int])
	})
}

// Int64Path constructs a single-parameter PathBuilder[int64] from a pattern
// containing static literals and exactly one :name or {name} parameter
// (for example "/notes/:id").
func Int64Path(pattern string) PathBuilder[int64] {
	return parseSingleParamPattern(pattern, false, func(b PathBuilder[int64], name string, _ bool) PathBuilder[int64] {
		return b.Int64(name, identityProj[int64])
	})
}

// ParamPath constructs a custom-typed single-parameter PathBuilder[T] from a
// pattern containing static literals and exactly one :name or {name} parameter.
func ParamPath[T any](pattern string, decode func(string) (T, error), encode func(T) string) PathBuilder[T] {
	return parseSingleParamPattern(pattern, false, func(b PathBuilder[T], name string, _ bool) PathBuilder[T] {
		return Param(b, name, decode, encode, identityProj[T])
	})
}

func parseSingleParamPattern[T any](
	pattern string,
	allowRest bool,
	appendParam func(b PathBuilder[T], name string, isRest bool) PathBuilder[T],
) PathBuilder[T] {
	if !strings.HasPrefix(pattern, "/") {
		return PathBuilder[T]{err: fmt.Errorf("router: pattern %q must start with '/'", pattern)}
	}
	if strings.ContainsAny(pattern, "?#") {
		return PathBuilder[T]{err: fmt.Errorf("router: pattern %q must not contain query or fragment", pattern)}
	}
	if pattern == "/" {
		return PathBuilder[T]{err: fmt.Errorf("router: pattern %q must contain exactly 1 parameter, got 0", pattern)}
	}
	parts := strings.Split(pattern[1:], "/")
	b := Path[T]()
	paramCount := 0
	for _, raw := range parts {
		if raw == "" {
			return PathBuilder[T]{err: fmt.Errorf("router: pattern %q contains an empty segment", pattern)}
		}
		name, isParam, isRest, err := parsePatternSegment(raw, pattern)
		if err != nil {
			return PathBuilder[T]{err: err}
		}
		if !isParam {
			b = b.Lit(raw)
		} else {
			if isRest && !allowRest {
				return PathBuilder[T]{err: fmt.Errorf("router: rest segment %q in pattern %q is only supported by StringPath", name, pattern)}
			}
			paramCount++
			if paramCount > 1 {
				return PathBuilder[T]{err: fmt.Errorf("router: pattern %q must contain exactly 1 parameter", pattern)}
			}
			b = appendParam(b, name, isRest)
		}
		if b.err != nil {
			return PathBuilder[T]{err: b.err}
		}
	}
	if paramCount != 1 {
		return PathBuilder[T]{err: fmt.Errorf("router: pattern %q must contain exactly 1 parameter, got %d", pattern, paramCount)}
	}
	return b
}

func parsePatternSegment(raw, pattern string) (name string, isParam, isRest bool, err error) {
	switch {
	case strings.HasPrefix(raw, ":"):
		name = raw[1:]
		if strings.ContainsAny(name, ":*") {
			return "", false, false, fmt.Errorf("router: invalid param name %q in pattern %q", name, pattern)
		}
		return name, true, false, nil
	case strings.HasPrefix(raw, "*"):
		name = raw[1:]
		if strings.ContainsAny(name, ":*") {
			return "", false, false, fmt.Errorf("router: invalid rest param name %q in pattern %q", name, pattern)
		}
		return name, true, true, nil
	case strings.HasPrefix(raw, "{") || strings.HasSuffix(raw, "}"):
		if len(raw) < 2 || !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
			return "", false, false, fmt.Errorf("router: invalid segment %q in pattern %q", raw, pattern)
		}
		inner := raw[1 : len(raw)-1]
		if trimmed, ok := strings.CutSuffix(inner, "..."); ok {
			if strings.ContainsAny(trimmed, ":*") {
				return "", false, false, fmt.Errorf("router: invalid rest param name %q in pattern %q", trimmed, pattern)
			}
			return trimmed, true, true, nil
		}
		if strings.ContainsAny(inner, ":*") {
			return "", false, false, fmt.Errorf("router: invalid param name %q in pattern %q", inner, pattern)
		}
		return inner, true, false, nil
	default:
		return raw, false, false, nil
	}
}

func validProjection[P, T any](proj func(*P) *T) bool {
	return proj != nil && proj(new(P)) != nil
}

func (b PathBuilder[P]) appendSeg(seg segmentSpec[P]) PathBuilder[P] {
	if b.err != nil {
		return b
	}
	if len(b.segments) > 0 && b.segments[len(b.segments)-1].kind == segRest {
		b.err = fmt.Errorf("router: rest segment %q must be the final segment", b.segments[len(b.segments)-1].name)
		return b
	}
	b.segments = append(slices.Clip(b.segments), seg)
	return b
}

// Lit appends a static literal path segment (for example "notes").
func (b PathBuilder[P]) Lit(seg string) PathBuilder[P] {
	if b.err != nil {
		return b
	}
	if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/{}") {
		b.err = fmt.Errorf("router: invalid literal segment %q", seg)
		return b
	}
	return b.appendSeg(segmentSpec[P]{
		kind: segLiteral,
		name: seg,
	})
}

// Str appends a string parameter segment.
func (b PathBuilder[P]) Str(name string, proj func(*P) *string) PathBuilder[P] {
	return Param(b, name, decodeString, encodeString, proj)
}

// Int appends a base-10 int parameter segment.
func (b PathBuilder[P]) Int(name string, proj func(*P) *int) PathBuilder[P] {
	return Param(b, name, decodeInt(name), strconv.Itoa, proj)
}

// Int64 appends a base-10 int64 parameter segment.
func (b PathBuilder[P]) Int64(name string, proj func(*P) *int64) PathBuilder[P] {
	return Param(b, name, decodeInt64(name), func(v int64) string { return strconv.FormatInt(v, 10) }, proj)
}

// Param appends a custom-typed parameter segment to PathBuilder[P].
func Param[P any, V any](
	b PathBuilder[P],
	name string,
	decode func(string) (V, error),
	encode func(V) string,
	proj func(*P) *V,
) PathBuilder[P] {
	if b.err != nil {
		return b
	}
	if name == "" || strings.ContainsAny(name, "/{}.") {
		b.err = fmt.Errorf("router: invalid param name %q", name)
		return b
	}
	if decode == nil || encode == nil || !validProjection(proj) {
		b.err = fmt.Errorf("router: param %q requires non-nil decode, encode, and projection functions", name)
		return b
	}
	return b.appendSeg(segmentSpec[P]{
		kind: segParam,
		name: name,
		decode: func(p *P, raw string) error {
			v, err := decode(raw)
			if err != nil {
				return err
			}
			*proj(p) = v
			return nil
		},
		encode: func(p P) string {
			return escapeSegment(encode(*proj(&p)))
		},
	})
}

// Rest appends a trailing wildcard rest segment matching zero or more remaining path segments.
func (b PathBuilder[P]) Rest(name string, proj func(*P) *string) PathBuilder[P] {
	if b.err != nil {
		return b
	}
	if name == "" || strings.ContainsAny(name, "/{}.") {
		b.err = fmt.Errorf("router: invalid rest param name %q", name)
		return b
	}
	if !validProjection(proj) {
		b.err = fmt.Errorf("router: rest param %q requires non-nil projection", name)
		return b
	}
	return b.appendSeg(segmentSpec[P]{
		kind: segRest,
		name: name,
		decode: func(p *P, raw string) error {
			*proj(p) = raw
			return nil
		},
		encode: func(p P) string {
			v := *proj(&p)
			if v == "" {
				return ""
			}
			parts := strings.Split(v, "/")
			for i, part := range parts {
				parts[i] = escapeSegment(part)
			}
			return strings.Join(parts, "/")
		},
	})
}

// escapeSegment escapes a single path segment compatibly with ui.Router.escapeParts,
// keeping any literal '/' inside the segment encoded as %2F.
func escapeSegment(s string) string {
	u := url.URL{Path: "/" + s}
	return strings.ReplaceAll(u.EscapedPath()[1:], "/", "%2F")
}

// escapeParts mirrors ui.Router.escapeParts so multi-segment targets normalize identically.
func escapeParts(escaped string) string {
	parts := strings.Split(escaped, "/")
	for i, s := range parts {
		if unescaped, err := url.PathUnescape(s); err == nil {
			parts[i] = escapeSegment(unescaped)
		}
	}
	return strings.Join(parts, "/")
}

// resolveLocation normalizes target relative to baseLoc identically to ui.Router.resolve:
// resolves references, cleans path, normalizes segment escaping, strips #fragment, and keeps ?query.
func resolveLocation(baseLoc, target string) (loc string, ok bool) {
	ref, err := url.Parse(target)
	if err != nil {
		return "", false
	}
	// A root-relative path without escapes needs only path cleaning.
	if strings.HasPrefix(ref.Path, "/") && ref.RawPath == "" && ref.EscapedPath() == ref.Path {
		loc = path.Clean(ref.Path)
		if ref.RawQuery != "" {
			loc += "?" + ref.RawQuery
		}
		return loc, true
	}
	base := &url.URL{Path: "/"}
	if baseLoc != "" {
		if b, err := url.Parse(baseLoc); err == nil {
			base = b
		}
	}
	u := base.ResolveReference(ref)
	p := path.Clean("/" + escapeParts(u.EscapedPath()))
	loc = p
	if u.RawQuery != "" {
		loc += "?" + u.RawQuery
	}
	return loc, true
}

// segmentsOfLocation extracts unescaped path segments from a URL location,
// matching ui.Router.segmentsOf semantics (keeping %2F within its segment).
func segmentsOfLocation(loc string) []string {
	p := strings.Trim(pathOfLocation(loc), "/")
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	for i, s := range parts {
		if unescaped, err := url.PathUnescape(s); err == nil {
			parts[i] = unescaped
		}
	}
	return parts
}

func pathOfLocation(loc string) string {
	p, _, _ := strings.Cut(loc, "?")
	if p == "" {
		return "/"
	}
	return p
}
