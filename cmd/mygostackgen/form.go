package main

import (
	"fmt"
	"go/build"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"strconv"
	"strings"
)

func (o *output) form(m *model) error {
	if err := o.declare(m, m.name+"State", "New"+m.name+"State", "error", "bool", "nil"); err != nil {
		return err
	}
	ctx := o.use("context")
	form := o.use("github.com/Cyenoch/mygostack/form")
	o.printf("type %sState struct {\n Form *%s.Form\n", m.name, form)
	fields := map[string]string{}
	for _, f := range m.fields {
		switch f.name {
		case "Form", "Values", "Submit", "ResetTo", "Rebase":
			return fmt.Errorf("%s: %s conflicts with generated state", f.pos, f.name)
		}
		if strings.Contains(f.key, ",") {
			return fmt.Errorf("%s: put rules in a separate validate tag", f.pos)
		}
		fields[f.name] = f.typ
		o.printf("%s *%s.Field[%s]\n", f.name, form, f.typ)
	}
	o.printf(`}

func New%[1]sState(initial %[1]s, opts ...%[2]s.FormOptions) *%[1]sState {
    s := &%[1]sState{Form: %[2]s.New(opts...)}
`, m.name, form)
	for _, f := range m.fields {
		ctor := "NewField"
		if strings.HasPrefix(f.typ, "[]") {
			ctor = "NewSliceField"
		}
		o.printf("s.%s = %s.%s(s.Form, %s).WithName(%q)\n", f.name, form, ctor, o.snapshot(f, "initial."+f.name), f.key)
	}
	// Bind after construction so matches can refer to later fields.
	for _, f := range m.fields {
		if err := o.validators(f, fields, form); err != nil {
			return fmt.Errorf("%s: %s: %w", f.pos, f.name, err)
		}
	}
	o.printf("return s\n}\n\nfunc (s *%[1]sState) Values() (v %[1]s) {\n", m.name)
	for _, f := range m.fields {
		o.printf("v.%s = %s\n", f.name, o.snapshot(f, "s."+f.name+".Peek()"))
	}
	o.printf("return v\n}\n\nfunc (s *%[1]sState) Rebase(v %[1]s) {\n", m.name)
	for _, f := range m.fields {
		o.printf("s.%s.SetBaseline(%s)\n", f.name, o.snapshot(f, "v."+f.name))
	}
	o.printf(`}

func (s *%[1]sState) ResetTo(v %[1]s) {
    s.Rebase(v)
    s.Form.Reset()
}

func (s *%[1]sState) Submit(fn func(%[2]s.Context, %[1]s) error) bool {
    if fn == nil { return s.Form.SubmitWith(nil) }
    return s.Form.SubmitWith(func() func(%[2]s.Context) error {
        v := s.Values()
        return func(ctx %[2]s.Context) error { return fn(ctx, v) }
    })
}

`, m.name, ctx)
	return nil
}

func (o *output) snapshot(f field, expr string) string {
	if strings.HasPrefix(f.typ, "[]") {
		return o.use("slices") + ".Clone(" + expr + ")"
	}
	return expr
}

func (o *output) validators(f field, fields map[string]string, form string) error {
	rules, ok := f.tags["validate"]
	if !ok {
		return nil
	}
	var validators []string
	var match string
	seen := map[string]bool{}
	for rule := range strings.SplitSeq(rules, ",") {
		name, arg, hasArg := strings.Cut(rule, "=")
		if seen[name] {
			return fmt.Errorf("duplicate rule %q", name)
		}
		seen[name] = true
		if f.typ != "string" && (name == "required" || name == "email" || name == "url" || name == "minlen" || name == "maxlen") {
			return fmt.Errorf("%s requires string", name)
		}
		var call string
		switch name {
		case "required", "email", "url":
			if hasArg {
				return fmt.Errorf("unexpected argument to %s", name)
			}
			fn := map[string]string{"required": "Required", "email": "Email", "url": "URL"}[name]
			call = fmt.Sprintf("%s(%q)", fn, rule)
		case "minlen", "maxlen":
			n, err := strconv.ParseUint(arg, 10, strconv.IntSize-1)
			if err != nil {
				return fmt.Errorf("invalid %s length %q", name, arg)
			}
			fn := map[string]string{"minlen": "MinLen", "maxlen": "MaxLen"}[name]
			call = fmt.Sprintf("%s(%d,%q)", fn, n, rule)
		case "range":
			if strings.HasPrefix(f.typ, "[]") || f.typ == "string" || f.typ == "bool" {
				return fmt.Errorf("range requires a numeric type")
			}
			lo, hi, ok := strings.Cut(arg, "..")
			a, b := number(f.typ, lo), number(f.typ, hi)
			if !ok || a == nil || b == nil || constant.Compare(a, token.GTR, b) {
				return fmt.Errorf("invalid %s range %q", f.typ, arg)
			}
			call = fmt.Sprintf("Range[%s](%s,%s,%q)", f.typ, literal(a), literal(b), rule)
		case "match":
			if fields[arg] == "" {
				return fmt.Errorf("match target %q is missing or skipped", arg)
			}
			if arg == f.name || fields[arg] != f.typ || strings.HasPrefix(f.typ, "[]") {
				return fmt.Errorf("match requires another comparable field of the same type as %s", arg)
			}
			match = arg
			call = fmt.Sprintf("MatchField(s.%s,%q)", arg, rule)
		default:
			return fmt.Errorf("unknown rule %q", rule)
		}
		validators = append(validators, form+"."+call)
	}
	o.printf("s.%s.WithValidate(%s)", f.name, strings.Join(validators, ", "))
	if match != "" {
		o.printf(".WithListenTo(s.%s)", match)
	}
	o.printf("\n")
	return nil
}

func literal(n constant.Value) string {
	if n.Kind() == constant.Float {
		v, _ := constant.Float64Val(n)
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	return n.ExactString()
}

func number(typ, raw string) constant.Value {
	basic := types.Universe.Lookup(typ).Type().(*types.Basic)
	bits := int(types.SizesFor("gc", build.Default.GOARCH).Sizeof(basic)) * 8
	switch {
	case basic.Info()&types.IsFloat != 0:
		n, err := strconv.ParseFloat(raw, bits)
		if err == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
			return constant.MakeFloat64(n)
		}
	case basic.Info()&types.IsUnsigned != 0:
		n, err := strconv.ParseUint(raw, 10, bits)
		if err == nil {
			return constant.MakeUint64(n)
		}
	default:
		n, err := strconv.ParseInt(raw, 10, bits)
		if err == nil {
			return constant.MakeInt64(n)
		}
	}
	return nil
}
