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

// PathBuilder declaratively constructs typed path segments for parameter struct P
// with zero reflection and zero regex.
type PathBuilder[P any] struct {
	segments []segmentSpec[P]
	err      error
}

// Path starts a typed path builder for parameter struct P.
func Path[P any]() PathBuilder[P] {
	return PathBuilder[P]{}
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
	if seg == "" || strings.ContainsAny(seg, "/{}") {
		b.err = fmt.Errorf("router: invalid literal segment %q", seg)
		return b
	}
	return b.appendSeg(segmentSpec[P]{
		kind: segLiteral,
		name: seg,
	})
}

// Str appends a string parameter segment.
func (b PathBuilder[P]) Str(name string, get func(P) string, set func(*P, string)) PathBuilder[P] {
	return Param(b, name,
		func(raw string) (string, error) { return raw, nil },
		func(v string) string { return v },
		get, set,
	)
}

// Int appends a base-10 int parameter segment.
func (b PathBuilder[P]) Int(name string, get func(P) int, set func(*P, int)) PathBuilder[P] {
	return Param(b, name,
		func(raw string) (int, error) {
			v, err := strconv.Atoi(raw)
			if err != nil {
				return 0, fmt.Errorf("%w: %q=%q: %w", ErrInvalidParam, name, raw, err)
			}
			return v, nil
		},
		strconv.Itoa,
		get, set,
	)
}

// Int64 appends a base-10 int64 parameter segment.
func (b PathBuilder[P]) Int64(name string, get func(P) int64, set func(*P, int64)) PathBuilder[P] {
	return Param(b, name,
		func(raw string) (int64, error) {
			v, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("%w: %q=%q: %w", ErrInvalidParam, name, raw, err)
			}
			return v, nil
		},
		func(v int64) string { return strconv.FormatInt(v, 10) },
		get, set,
	)
}

// Param appends a custom-typed parameter segment to PathBuilder[P].
func Param[P any, V any](
	b PathBuilder[P],
	name string,
	decode func(string) (V, error),
	encode func(V) string,
	get func(P) V,
	set func(*P, V),
) PathBuilder[P] {
	if b.err != nil {
		return b
	}
	if name == "" || strings.ContainsAny(name, "/{}.") {
		b.err = fmt.Errorf("router: invalid param name %q", name)
		return b
	}
	if decode == nil || encode == nil || get == nil || set == nil {
		b.err = fmt.Errorf("router: param %q requires non-nil decode, encode, get, and set functions", name)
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
			set(p, v)
			return nil
		},
		encode: func(p P) string {
			return escapeSegment(encode(get(p)))
		},
	})
}

// Rest appends a trailing wildcard rest segment matching zero or more remaining path segments.
func (b PathBuilder[P]) Rest(name string, get func(P) string, set func(*P, string)) PathBuilder[P] {
	if b.err != nil {
		return b
	}
	if name == "" || strings.ContainsAny(name, "/{}.") {
		b.err = fmt.Errorf("router: invalid rest param name %q", name)
		return b
	}
	if get == nil || set == nil {
		b.err = fmt.Errorf("router: rest param %q requires non-nil get and set functions", name)
		return b
	}
	return b.appendSeg(segmentSpec[P]{
		kind: segRest,
		name: name,
		decode: func(p *P, raw string) error {
			set(p, raw)
			return nil
		},
		encode: func(p P) string {
			v := strings.Trim(get(p), "/")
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
	u, err := url.Parse(loc)
	if err != nil {
		return nil
	}
	p := strings.Trim(u.EscapedPath(), "/")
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
	if u, err := url.Parse(loc); err == nil {
		if ep := u.EscapedPath(); ep != "" {
			return ep
		}
	}
	if i := strings.IndexByte(loc, '?'); i >= 0 {
		p := loc[:i]
		if p == "" {
			return "/"
		}
		return p
	}
	if loc == "" {
		return "/"
	}
	return loc
}
