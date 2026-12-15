package main

import (
	"fmt"
	"go/token"
	"go/types"
	"slices"
	"strings"
)

func (o *output) fsm(p *sourcePackage, m *model) error {
	if err := o.declare(m, m.name+"Cases", "Match"+m.name, "All"+m.name+"s", "string", "nil", "panic", "any"); err != nil {
		return err
	}
	scope := o.pkg.Scope()
	state := scope.Lookup(m.name).Type()
	if b, ok := state.Underlying().(*types.Basic); !ok || b.Info()&(types.IsInteger|types.IsString) == 0 {
		return fmt.Errorf("%s: expected an integer or string enum", m.pos)
	}
	var constants []*types.Const
	for _, name := range scope.Names() {
		if c, ok := scope.Lookup(name).(*types.Const); ok && types.Identical(c.Type(), state) {
			constants = append(constants, c)
		}
	}
	if len(constants) == 0 {
		return fmt.Errorf("%s: no constants for %s", m.pos, m.name)
	}
	slices.SortFunc(constants, func(a, b *types.Const) int { return int(a.Pos() - b.Pos()) })
	seen := map[string]token.Position{}
	var names []string
	s, cases, result := o.available("s"), o.available("cases"), o.available("R")
	o.printf("func (%s %s) String() string {\nswitch %s {\n", s, m.name, s)
	for _, c := range constants {
		value := c.Val().ExactString()
		if pos := seen[value]; pos.IsValid() {
			return fmt.Errorf("%s: duplicate %s value %s at %s", p.fset.Position(c.Pos()), m.name, value, pos)
		}
		seen[value] = p.fset.Position(c.Pos())
		names = append(names, c.Name())
		o.printf("case %s: return %q\n", c.Name(), c.Name())
	}
	o.printf("}\nreturn %q\n}\n\n", "unknown "+m.name)
	o.printf("func All%[1]ss() []%[1]s {return []%[1]s{%[2]s}}\n\n", m.name, strings.Join(names, ","))
	o.printf("type %sCases[%s any] struct {\n", m.name, result)
	for _, name := range names {
		o.printf("%s func() %s\n", name, result)
	}
	o.printf("}\n\nfunc Match%[1]s[%[2]s any](%[3]s %[1]s, %[4]s %[1]sCases[%[2]s]) %[2]s {\n", m.name, result, s, cases)
	for _, name := range names {
		o.printf("if %s.%s == nil { panic(%q) }\n", cases, name, "missing "+m.name+" case "+name)
	}
	o.printf("switch %s {\n", s)
	for _, name := range names {
		o.printf("case %s: return %s.%s()\n", name, cases, name)
	}
	o.printf("}\npanic(%q)\n}\n\n", "unknown "+m.name)
	return nil
}
