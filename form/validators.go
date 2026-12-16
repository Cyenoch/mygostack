package form

import (
	"cmp"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SyncValidator returns the first error message or an empty string on success.
type SyncValidator[T any] = func(T) string

// All runs validators in order until one fails.
func All[T any](validators ...SyncValidator[T]) SyncValidator[T] {
	return func(v T) string {
		for _, validate := range validators {
			if msg := validate(v); msg != "" {
				return msg
			}
		}
		return ""
	}
}

// Trimmed runs validators in order on a trimmed copy of the field value.
func Trimmed(validators ...SyncValidator[string]) SyncValidator[string] {
	validate := All(validators...)
	return func(v string) string { return validate(strings.TrimSpace(v)) }
}

// Required rejects empty and whitespace-only strings.
func Required(msg string) SyncValidator[string] {
	return func(v string) string {
		if strings.TrimSpace(v) == "" {
			return msg
		}
		return ""
	}
}

// MinLen requires at least n Unicode code points.
func MinLen(n int, msg string) SyncValidator[string] {
	return func(v string) string {
		if utf8.RuneCountInString(v) < n {
			return msg
		}
		return ""
	}
}

// MaxLen allows up to n Unicode code points.
func MaxLen(n int, msg string) SyncValidator[string] {
	return func(v string) string {
		if utf8.RuneCountInString(v) > n {
			return msg
		}
		return ""
	}
}

// Range accepts values in the inclusive interval [min, max].
func Range[T cmp.Ordered](min, max T, msg string) SyncValidator[T] {
	return func(v T) string {
		if min <= v && v <= max {
			return ""
		}
		return msg
	}
}

// Email accepts a bare mailbox without whitespace and with a dotted domain.
func Email(msg string) SyncValidator[string] {
	return func(v string) string {
		addr, err := mail.ParseAddress(v)
		if err != nil || addr.Address != v || strings.IndexFunc(v, unicode.IsSpace) >= 0 {
			return msg
		}
		_, domain, _ := strings.Cut(v, "@")
		if !strings.Contains(domain, ".") || !validDomain(domain) {
			return msg
		}
		return ""
	}
}

func validDomain(domain string) bool {
	for label := range strings.SplitSeq(domain, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if r != '-' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
				return false
			}
		}
	}
	return true
}

// URL accepts absolute HTTP(S) request URIs without fragments. Host labels must
// be nonempty, and an explicit port must be in the range 1–65535.
func URL(msg string) SyncValidator[string] {
	return func(v string) string {
		if strings.Contains(v, "#") || strings.IndexFunc(v, unicode.IsSpace) >= 0 {
			return msg
		}
		u, err := url.ParseRequestURI(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.HasSuffix(u.Host, ":") {
			return msg
		}
		if !strings.HasPrefix(u.Host, "[") && !validDomain(u.Hostname()) {
			return msg
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return msg
			}
		}
		if _, err := url.QueryUnescape(u.RawQuery); err != nil {
			return msg
		}
		return ""
	}
}

// MatchField compares against other at validation time. Use WithListenTo for live updates,
// or Field.WithMatch to attach both the equality rule and dependency listener together.
func MatchField[T comparable](other *Field[T], msg string) SyncValidator[T] {
	return func(v T) string {
		if v != other.Peek() {
			return msg
		}
		return ""
	}
}
