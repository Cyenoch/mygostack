package main

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"
)

func (p *sourcePackage) structFields(m *model, visit func(field, int) error) error {
	index := 0
	for _, node := range p.decls[m.name].Type.(*ast.StructType).Fields.List {
		tags, err := parseTags(node.Tag)
		if err != nil {
			return fmt.Errorf("%s: %w", p.fset.Position(node.Pos()), err)
		}
		if len(node.Names) == 0 {
			return fmt.Errorf("%s: expected a named field", p.fset.Position(node.Pos()))
		}
		for _, id := range node.Names {
			f := field{pos: p.fset.Position(id.Pos()), name: id.Name, tags: tags}
			if id.Name == "_" {
				return fmt.Errorf("%s: expected a named field", f.pos)
			}
			if err := visit(f, index); err != nil {
				return fmt.Errorf("%s: %s: %w", f.pos, f.name, err)
			}
			index++
		}
	}
	return nil
}

func (o *output) table(p *sourcePackage, m *model) error {
	if err := o.declare(m, m.name+"Fields", m.name+"Columns", m.name+"SortableIDs", "string"); err != nil {
		return err
	}
	grid := o.use("github.com/Cyenoch/mygostack/table")
	st := o.pkg.Scope().Lookup(m.name).Type().Underlying().(*types.Struct)
	seen := map[string]token.Position{}
	var fields, values, columns, ids strings.Builder
	err := p.structFields(m, func(f field, i int) error {
		if f.tags["table"] == "-" {
			return nil
		}
		id, option, tagged := strings.Cut(f.tags["table"], ",")
		if id == "" {
			id = strings.ToLower(f.name)
		}
		if tagged && option != "sort" && option != "nosort" {
			return fmt.Errorf("unknown table option %q", option)
		}
		if strings.HasPrefix(id, "-") || strings.TrimSpace(id) != id {
			return fmt.Errorf("invalid column ID %q", id)
		}
		if pos := seen[id]; pos.IsValid() {
			return fmt.Errorf("duplicate column ID %q at %s", id, pos)
		}
		seen[id] = f.pos
		t := st.Field(i).Type()
		basic, _ := t.Underlying().(*types.Basic)
		ordered := basic != nil && basic.Info()&types.IsOrdered != 0
		boolean := basic != nil && basic.Kind() == types.Bool
		if option == "nosort" {
			fmt.Fprintf(&columns, "%s.Display[%s](%q),\n", grid, m.name, id)
		} else {
			fmt.Fprintf(&columns, "%sFields.%s.Column(),\n", m.name, f.name)
			fmt.Fprintf(&ids, "%q,", id)
		}
		if !ordered && !boolean && !isNamed(t, "time", "Time") {
			if option == "nosort" {
				return nil
			}
			return fmt.Errorf("no ordering for %s, use nosort or skip the column", t)
		}
		typ := o.typeName(t)
		ctor, compare := "Ordered", ""
		if boolean {
			if err := o.declare(m, "int"); err != nil {
				return err
			}
			ctor, compare = "By", fmt.Sprintf(",func(a,b %s) int {if a==b{return 0}; if a{return 1}; return -1}", typ)
		} else if !ordered {
			ctor, compare = "By", ","+typ+".Compare"
		}
		fmt.Fprintf(&fields, "%s %s.Field[%s,%s]\n", f.name, grid, m.name, typ)
		fmt.Fprintf(&values, "%s:%s.%s(%q,func(r %s) %s{return r.%s}%s),\n", f.name, grid, ctor, id, m.name, typ, f.name, compare)
		return nil
	})
	if err != nil {
		return err
	}
	o.printf("var %sFields = struct{\n%s}{\n%s}\n\n", m.name, fields.String(), values.String())
	o.printf("func %[1]sColumns() []%[2]s.Column[%[1]s] {return []%[2]s.Column[%[1]s]{\n%[3]s}}\n\n", m.name, grid, columns.String())
	o.printf("func %sSortableIDs() []string {return []string{%s}}\n\n", m.name, ids.String())
	return nil
}

func isNamed(t types.Type, path, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == path && n.Obj().Name() == name
}
