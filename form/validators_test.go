package form_test

import (
	"math"
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/form"
)

func TestStringRules(t *testing.T) {
	check := form.All(form.Required("required"), form.MinLen(2, "short"), form.MaxLen(3, "long"))
	for input, want := range map[string]string{" \t": "required", "🦊": "short", "猫狐": "", "猫狐狗": "", "猫狐狗犬": "long"} {
		if got := check(input); got != want {
			t.Errorf("%q: got %q, want %q", input, got, want)
		}
	}
	stop := form.All(form.Required("missing"), func(string) string { panic("unexpected validator") })
	if stop("") != "missing" {
		t.Fatal("missing required error")
	}
}

func TestAddressRules(t *testing.T) {
	for _, tc := range []struct {
		check          form.SyncValidator[string]
		valid, invalid []string
	}{
		{form.Email("email"),
			[]string{"a+b@example.org", "a.b@sub.example.com", "a@例子.中国", "a@" + strings.Repeat("x", 63) + ".com"},
			[]string{"", "a@", "a b@x.com", "a@x..com", "a@b@c.com", "A <a@example.org>", "a@-x.com",
				"a\u00a0b@example.org", "a\u3000b@example.org", "a@" + strings.Repeat("x", 64) + ".com"}},
		{form.URL("url"),
			[]string{"https://example.org/a?b=c", "http://[::1]:80", "http://localhost:65535/path%23x"},
			[]string{"", "/local", "https://", "https://x/a b", "javascript:alert(1)", "http://:80", "http://.",
				"https://bad..com", "http://foo:65536", "https://foo:", "https://foo:0", "https://example.org#section",
				"https://example.org/page#section", "https://example.org?x=%GG"}},
	} {
		for _, v := range tc.valid {
			if tc.check(v) != "" {
				t.Errorf("rejected %q", v)
			}
		}
		for _, v := range tc.invalid {
			if tc.check(v) == "" {
				t.Errorf("accepted %q", v)
			}
		}
	}
}

func TestRangeInclusive(t *testing.T) {
	check := form.Range(-1.0, 1.0, "outside")
	if check(-1) != "" || check(1) != "" || check(2) != "outside" || check(math.NaN()) != "outside" {
		t.Fatal("invalid range result")
	}
	f := form.New()
	x := form.NewField(f, math.NaN()).WithValidate(check)
	if f.Submit(nil) || x.Error() != "outside" {
		t.Fatal("lost range error for NaN")
	}
}

func TestSliceEquality(t *testing.T) {
	f := form.New()
	x := form.NewSliceField(f, []int{1})
	x.Set([]int{1})
	if x.Touched() || f.PeekDirty() {
		t.Fatal("equal slices caused an edit")
	}
	x.Set([]int{2})
	if !f.PeekDirty() {
		t.Fatal("missed a slice edit")
	}
	x.Reset()
	if f.PeekDirty() || x.Peek()[0] != 1 {
		t.Fatal("slice reset failed")
	}
}
