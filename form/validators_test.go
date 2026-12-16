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

func TestTrimmedValidatesWithoutEditing(t *testing.T) {
	const raw = "\u3000alex@example.org\t"
	email := form.NewField(form.New(), raw).WithValidate(form.Trimmed(form.Required("missing"), form.Email("invalid")))
	if email.Validate().Phase != form.FieldValid || email.Peek() != raw || email.PeekDirty() {
		t.Fatal(email.PeekStatus(), email.Peek())
	}
	email.Set(" \t")
	if got := email.Validate().Msg; got != "missing" {
		t.Fatal(got)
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

func TestFieldWithMatchValidationAndSubmit(t *testing.T) {
	f := form.New()
	password := form.NewField(f, "").WithName("password")
	confirm := form.NewField(f, "").
		WithValidate(form.Required("confirm required")).
		WithMatch(password, "passwords must match").
		WithValidate(form.MinLen(4, "too short")).
		WithName("confirm")

	// Untouched target stays Idle when dependency changes.
	password.Set("abc")
	if confirm.PeekStatus().Phase != form.FieldIdle || confirm.Touched() || confirm.PeekDirty() {
		t.Fatalf("expected untouched confirm Idle/clean, got %+v touched=%v dirty=%v", confirm.PeekStatus(), confirm.Touched(), confirm.PeekDirty())
	}

	// Submit validates untouched field and respects validator order: Required -> WithMatch.
	if f.Submit(nil) || f.PeekPhase() != form.FormIdle {
		t.Fatalf("expected Submit blocked on empty confirm, phase=%v", f.PeekPhase())
	}
	if st := confirm.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorSync || st.Msg != "confirm required" {
		t.Fatalf("expected Required before WithMatch, got %+v", st)
	}

	// Passing Required hits WithMatch.
	confirm.Set("ab")
	if st := confirm.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorSync || st.Msg != "passwords must match" {
		t.Fatalf("expected WithMatch error, got %+v", st)
	}

	// Changing other to match runs next validator (MinLen) in order.
	password.Set("ab")
	if st := confirm.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorSync || st.Msg != "too short" {
		t.Fatalf("expected MinLen after WithMatch passes, got %+v", st)
	}

	// Fixing both clears error and allows Submit.
	confirm.Set("abcd")
	if confirm.Error() != "passwords must match" {
		t.Fatalf("expected mismatch before updating password, got %+v", confirm.PeekStatus())
	}
	password.Set("abcd")
	if st := confirm.PeekStatus(); st.Phase != form.FieldValid || st.Msg != "" {
		t.Fatalf("expected live revalidation to clear mismatch, got %+v", st)
	}
	if !f.Submit(nil) || f.PeekPhase() != form.FormSubmitted {
		t.Fatalf("expected Submit to succeed, phase=%v", f.PeekPhase())
	}

	// Post-submit edit on other still revalidates target.
	password.Set("abcd!")
	if st := confirm.PeekStatus(); st.Phase != form.FieldInvalid || st.Source != form.ErrorSync || st.Msg != "passwords must match" {
		t.Fatalf("expected post-submit mismatch, got %+v", st)
	}
	if f.Submit(nil) {
		t.Fatal("expected Submit blocked after password diverged")
	}

	// Works for non-comparable slice fields via Field.equal.
	sf := form.New()
	tagsA := form.NewSliceField(sf, []string{"go"})
	tagsB := form.NewSliceField(sf, []string{"rust"}).WithMatch(tagsA, "tags differ")
	tagsB.Blur()
	if tagsB.Error() != "tags differ" {
		t.Fatalf("expected slice WithMatch error, got %+v", tagsB.PeekStatus())
	}
	tagsA.Set([]string{"rust"})
	if tagsB.Phase() != form.FieldValid {
		t.Fatalf("expected slice WithMatch valid after source change, got %+v", tagsB.PeekStatus())
	}
}

func TestFieldWithMatchDefensiveAndCrossError(t *testing.T) {
	f := form.New()
	a := form.NewField(f, "v")
	if got := a.WithMatch(nil, "nil mismatch"); got != a {
		t.Fatal("WithMatch(nil) did not return receiver")
	}
	if got := a.WithMatch(a, "self mismatch"); got != a {
		t.Fatal("WithMatch(self) did not return receiver")
	}
	a.Set("v2")
	a.Blur()
	if a.Phase() != form.FieldValid || !f.Submit(nil) {
		t.Fatalf("nil/self WithMatch blocked valid field: %+v phase=%v", a.PeekStatus(), f.PeekPhase())
	}

	// ErrorSync from WithMatch takes precedence over ErrorCross; ErrorCross runs once WithMatch passes.
	f2 := form.New()
	src := form.NewField(f2, "a")
	dst := form.NewField(f2, "b").WithMatch(src, "mismatch")
	crossCalls := 0
	f2.AddValidator(func(s *form.ErrorSink) {
		crossCalls++
		if dst.Peek() == "reserved" {
			s.Set(dst, "cross error")
		}
	})
	if f2.Submit(nil) || dst.PeekStatus().Source != form.ErrorSync || crossCalls != 0 {
		t.Fatalf("expected ErrorSync to short-circuit ErrorCross, status=%+v crossCalls=%d", dst.PeekStatus(), crossCalls)
	}
	src.Set("reserved")
	dst.Set("reserved")
	if f2.Submit(nil) || dst.PeekStatus().Source != form.ErrorCross || dst.Error() != "cross error" || crossCalls != 1 {
		t.Fatalf("expected ErrorCross after WithMatch passed, status=%+v crossCalls=%d", dst.PeekStatus(), crossCalls)
	}
}
