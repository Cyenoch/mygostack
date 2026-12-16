package fuzzy

import (
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Range is a half-open UTF-8 byte interval [Start, End) in the matched text.
// Adjacent matched characters are automatically coalesced into minimal runs,
// allowing zero-copy text[r.Start:r.End] slicing for ui.Span construction.
type Range struct {
	Start int
	End   int
}

// Match describes a single matched item from a search or single-string match.
type Match struct {
	Index  int     // index in source slice
	Score  int     // higher is better
	Ranges []Range // sorted, non-overlapping, merged UTF-8 byte ranges
}

// FieldMatch describes a multi-field search hit. Ranges are byte offsets
// in the field that contributed the most to Score.
type FieldMatch struct {
	Match
	Field int // index of the best-scoring field for Ranges
}

// Weights configures the scoring rewards and penalties used during alignment.
type Weights struct {
	Match         int // base per matched rune (default 16)
	Consecutive   int // contiguous bonus (default 16)
	Boundary      int // after '/', '_', '-', '.', ' ', ':' (default 24)
	PathSep       int // extra bonus after '/' (default 28)
	CamelCase     int // lower->Upper or alpha->digit hump (default 22)
	FirstChar     int // match at index 0 (default 28)
	ExactPrefix   int // contiguous prefix from index 0 (default 64)
	GapStart      int // first skipped rune penalty (default -3)
	GapExtend     int // subsequent skipped rune penalty (default -1)
	LengthPenalty int // tie-breaker favoring shorter strings (default -1 per extra rune)
}

// DefaultWeights returns the default scoring weights tuned for file paths,
// command palettes, and mixed CJK/ASCII labels.
func DefaultWeights() Weights {
	return Weights{
		Match:         16,
		Consecutive:   16,
		Boundary:      24,
		PathSep:       28,
		CamelCase:     22,
		FirstChar:     28,
		ExactPrefix:   64,
		GapStart:      -3,
		GapExtend:     -1,
		LengthPenalty: -1,
	}
}

type config struct {
	compiled        bool
	caseSensitive   bool
	multiTerm       bool
	crossFieldTerms bool
	maxResults      int
	minScore        int
	weights         Weights
}

func defaultConfig() config {
	return config{
		compiled:  true,
		multiTerm: true,
		minScore:  math.MinInt,
		weights:   DefaultWeights(),
	}
}

// Option configures [Compile], [Matcher.MatchFields], [MatchString], [Search], and [SearchFunc].
type Option func(*config)

func (c *config) apply(opts []Option) {
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
}

// WithCaseSensitive controls whether matching distinguishes letter case.
// By default (false), ASCII bytes fold without allocation and non-ASCII runes
// use [unicode.SimpleFold].
func WithCaseSensitive(on bool) Option {
	return func(c *config) {
		c.caseSensitive = on
	}
}

// WithMultiTerm controls whether whitespace splits the query into independent
// space-separated AND terms (default true).
func WithMultiTerm(on bool) Option {
	return func(c *config) {
		c.multiTerm = on
	}
}

// WithCrossFieldTerms lets [Matcher.MatchFields] and [Matcher.SearchFieldsInto]
// match each query term in a different positive-weight field. By default, one
// field must match all terms. [WithMultiTerm] controls how the query is split.
func WithCrossFieldTerms(on bool) Option {
	return func(c *config) {
		c.crossFieldTerms = on
	}
}

// WithMaxResults caps the number of returned matches to the top n scores.
// A value <= 0 returns all matches.
func WithMaxResults(n int) Option {
	return func(c *config) {
		c.maxResults = n
	}
}

// WithMinScore requires a final score of at least min, after weighting and
// length penalties. By default all scores qualify. Empty queries always match.
func WithMinScore(min int) Option {
	return func(c *config) { c.minScore = min }
}

// WithWeights overrides the scoring weights used to evaluate matches.
func WithWeights(w Weights) Option {
	return func(c *config) {
		c.weights = w
	}
}

type compiledTerm struct {
	raw              string
	asciiBytes       []byte // folded (if !caseSensitive) or raw ASCII bytes when asciiOnly is true
	runes            []rune
	asciiOnly        bool
	asciiLettersOnly bool // all bytes in asciiBytes are 'a'..'z'
	hasNonASCIIFold  bool // true if !caseSensitive and any rune folds outside ASCII (e.g. 'k', 's')
	noUnicodeFold    bool // true if every rune satisfies unicode.SimpleFold(r) == r
}

// Pattern is a pre-compiled query ready for repeated matching.
type Pattern struct {
	terms         []compiledTerm
	totalQueryLen int
	cfg           config
}

// Compile compiles query with opts into a reusable [Pattern].
func Compile(query string, opts ...Option) Pattern {
	cfg := defaultConfig()
	cfg.apply(opts)

	var parts []string
	if cfg.multiTerm {
		parts = strings.Fields(query)
	} else if query != "" {
		parts = []string{query}
	}

	if len(parts) == 0 {
		return Pattern{cfg: cfg}
	}

	terms := make([]compiledTerm, 0, len(parts))
	totalRunes := 0
	for _, part := range parts {
		if part == "" {
			continue
		}
		ct := compileTerm(part, cfg.caseSensitive)
		totalRunes += len(ct.runes)
		terms = append(terms, ct)
	}
	return Pattern{
		terms:         terms,
		totalQueryLen: totalRunes,
		cfg:           cfg,
	}
}

// Empty reports whether p contains no query terms and matches every candidate.
func (p Pattern) Empty() bool {
	return len(p.terms) == 0
}

func compileTerm(raw string, caseSensitive bool) compiledTerm {
	ascii := isASCIIString(raw)
	runes := make([]rune, 0, len(raw))
	for _, r := range raw {
		runes = append(runes, r)
	}
	var asciiBytes []byte
	asciiLettersOnly := ascii && !caseSensitive
	hasNonASCIIFold := false
	noUnicodeFold := true
	if !caseSensitive {
		for _, r := range runes {
			if unicode.SimpleFold(r) != r {
				noUnicodeFold = false
				break
			}
		}
	}
	if ascii {
		asciiBytes = make([]byte, len(raw))
		for i := 0; i < len(raw); i++ {
			b := raw[i]
			if !caseSensitive && 'A' <= b && b <= 'Z' {
				b += 'a' - 'A'
			}
			asciiBytes[i] = b
			if asciiLettersOnly && (b < 'a' || b > 'z') {
				asciiLettersOnly = false
			}
		}
		if !caseSensitive {
			for _, r := range runes {
				for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
					if f >= utf8.RuneSelf {
						hasNonASCIIFold = true
						break
					}
				}
				if hasNonASCIIFold {
					break
				}
			}
		}
	}
	return compiledTerm{
		raw:              raw,
		asciiBytes:       asciiBytes,
		runes:            runes,
		asciiOnly:        ascii,
		asciiLettersOnly: asciiLettersOnly,
		hasNonASCIIFold:  hasNonASCIIFold,
		noUnicodeFold:    noUnicodeFold,
	}
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}
