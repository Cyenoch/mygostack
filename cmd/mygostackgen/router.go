package main

import (
	"fmt"
	"strconv"
	"strings"
)

func (o *output) router(models []*model) error {
	var routes []*model
	var rt string
	byName := make(map[string]*model)
	children := make(map[string][]*model)
	for _, m := range models {
		if m.kind != "route" && m.kind != "search" {
			continue
		}
		rt = o.use("github.com/Cyenoch/mygostack/router")
		byName[m.name] = m
		if m.kind == "search" {
			if err := o.codec(m, rt); err != nil {
				return err
			}
			continue
		}
		routes = append(routes, m)
		children[m.parent] = append(children[m.parent], m)
	}
	if len(routes) == 0 {
		return nil
	}
	if err := o.declare(routes[0], "Handlers", "BindRoutes", "error", "nil"); err != nil {
		return err
	}
	for _, m := range routes {
		if m.search != "" {
			if s := byName[m.search]; s == nil || s.kind != "search" {
				return fmt.Errorf("%s: unknown search type %s", m.pos, m.search)
			}
		}
		if err := o.route(m, byName[m.parent], len(children[m.name]) > 0, rt); err != nil {
			return err
		}
	}
	errs := o.use("errors")
	if len(children) > 1 {
		if err := o.declare(routes[0], "mygostackOutlet", "any"); err != nil {
			return err
		}
		o.printf("func mygostackOutlet[C,E any](_ C, outlet func() E) { outlet() }\n\n")
	}
	o.printf("type Handlers struct {\n")
	for _, m := range routes {
		s := m.search
		if s == "" {
			s = rt + ".NoSearch"
		}
		o.printf("%s func(*%s.Context[%s,%s])\n", m.name, rt, m.name, s)
	}
	o.printf("}\n\nfunc BindRoutes(h Handlers) (*%s.Tree, error) {\n", rt)
	for _, m := range routes {
		o.printf("if h.%s == nil { return nil, %s.New(%q) }\n", m.name, errs, "missing handler for "+m.name)
	}
	o.printf("return %s.NewTree(\n", rt)
	o.nodes("", children, rt)
	o.printf(")\n}\n")
	return nil
}

func (o *output) nodes(parent string, children map[string][]*model, rt string) {
	for _, m := range children[parent] {
		if len(children[m.name]) == 0 {
			o.printf("%[2]s.Node(%[1]sRoute,h.%[1]s),\n", m.name, rt)
			continue
		}
		o.printf("%[2]s.LayoutNode(%[1]sLayout, mygostackOutlet,\n%[2]s.Index(%[1]sRoute,h.%[1]s),\n", m.name, rt)
		o.nodes(m.name, children, rt)
		o.printf("),\n")
	}
}

func (o *output) route(m, parent *model, layout bool, rt string) error {
	if err := o.declare(m, m.name+"Path", m.name+"Route"); err != nil {
		return err
	}
	if !strings.HasPrefix(m.pattern, "/") || strings.ContainsAny(m.pattern, "?#{}") {
		return fmt.Errorf("%s: invalid route pattern %q", m.pos, m.pattern)
	}
	start := 0
	ctor := rt + ".Route"
	if layout {
		if err := o.declare(m, m.name+"Layout"); err != nil {
			return err
		}
		ctor = rt + ".Layout"
	}
	if m.parent != "" {
		if parent == nil || parent.kind != "route" || !strings.HasPrefix(m.pattern, parent.pattern+"/") {
			return fmt.Errorf("%s: expected a parent route %s with a matching prefix", m.pos, m.parent)
		}
		start = strings.Count(parent.pattern, "/")
		ctor = m.parent + "Layout.Child"
		if layout {
			ctor = m.parent + "Layout.SubLayout"
		}
	}
	if layout && m.pattern == "/" {
		return fmt.Errorf("%s: layout requires a non-empty prefix", m.pos)
	}
	if err := o.path(m, start, rt); err != nil {
		return err
	}
	if layout {
		o.printf("var %sLayout = %s(%q,%sPath)", m.name, ctor, m.name+".layout", m.name)
	} else {
		o.printf("var %sRoute = %s(%q,%sPath)", m.name, ctor, m.name, m.name)
	}
	if parent != nil {
		o.printf(".WithParent(func(p *%s)*%s {return &p.%s})", m.name, m.parent, m.parent)
	}
	if layout {
		// An index leaf keeps the parent's own URL addressable.
		o.printf("\nvar %[1]sRoute = %[1]sLayout.Child(%[1]q, %[2]s.Path[%[1]s]()).WithParent(func(p *%[1]s)*%[1]s {return p})", m.name, rt)
	}
	if m.search != "" {
		o.printf(".WithSearch(%sCodec)", m.search)
	}
	o.printf("\n\n")
	return nil
}

func (o *output) path(m *model, start int, rt string) error {
	fields := map[string]field{}
	for _, f := range m.fields {
		fields[f.key] = f
	}
	var segments []string
	if m.pattern != "/" {
		segments = strings.Split(m.pattern[1:], "/")
	}
	seen := map[string]bool{}
	o.printf("var %sPath = %s.Path[%s]()", m.name, rt, m.name)
	for i, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%s: invalid path segment %q", m.pos, seg)
		}
		if seg[0] != ':' && seg[0] != '*' {
			if i >= start {
				o.printf(".\nLit(%q)", seg)
			}
			continue
		}
		key := seg[1:]
		if key == "" || strings.ContainsAny(key, ".:*") {
			return fmt.Errorf("%s: invalid parameter %q", m.pos, key)
		}
		if seen[key] {
			return fmt.Errorf("%s: duplicate parameter %q", m.pos, key)
		}
		seen[key] = true
		if seg[0] == '*' && i != len(segments)-1 {
			return fmt.Errorf("%s: rest parameter must be last", m.pos)
		}
		if i < start {
			continue
		}
		f, ok := fields[key]
		if !ok {
			return fmt.Errorf("%s: missing path field for %q", m.pos, key)
		}
		delete(fields, key)
		method := map[string]string{"string": "Str", "int": "Int", "int64": "Int64"}[f.typ]
		if method == "" {
			return fmt.Errorf("%s: unsupported path type %s", f.pos, f.typ)
		}
		if seg[0] == '*' {
			if f.typ != "string" {
				return fmt.Errorf("%s: rest parameter must be a string", f.pos)
			}
			method = "Rest"
		}
		o.printf(".\n%s(%q,func(p *%s)*%s{return &p.%s})", method, key, m.name, f.typ, f.name)
	}
	for _, f := range m.fields {
		if _, ok := fields[f.key]; ok {
			return fmt.Errorf("%s: extra path field %q", f.pos, f.key)
		}
	}
	o.printf("\n")
	return nil
}

// QueryReader and QueryWriter also support int64, which has no Search builder method.
func (o *output) codec(m *model, rt string) error {
	if err := o.declare(m, m.name+"Codec", "bool", "true"); err != nil {
		return err
	}
	q, v, w := o.available("q"), o.available("v"), o.available("w")
	a, b := o.available("a"), o.available("b")
	var encode, equal strings.Builder
	o.printf("var %[1]sCodec = %[2]s.SearchCodec[%[1]s]{\nDecode:func(%[3]s %[2]s.QueryReader) %[1]s {return %[1]s{\n", m.name, rt, q)
	equal.WriteString("true")
	for _, f := range m.fields {
		def, has := f.tags["default"]
		method := map[string]string{"string": "String", "int": "Int", "int64": "Int64", "bool": "Bool", "[]string": "Strings"}[f.typ]
		switch f.typ {
		case "string":
			def = strconv.Quote(def)
		case "int", "int64":
			if !has {
				def = "0"
			}
			n := number(f.typ, def)
			if n == nil {
				return fmt.Errorf("%s: invalid %s default %q", f.pos, f.typ, def)
			}
			def = literal(n)
		case "bool":
			if err := o.declare(m, "false"); err != nil {
				return err
			}
			if !has {
				def = "false"
			}
			if def != "true" && def != "false" {
				return fmt.Errorf("%s: invalid bool default %q", f.pos, def)
			}
		case "[]string":
			if has {
				return fmt.Errorf("%s: []string cannot have a default", f.pos)
			}
			o.printf("%s:%s.Strings(%q),\n", f.name, q, f.key)
			fmt.Fprintf(&encode, "%s.Strings(%q,%s.%s)\n", w, f.key, v, f.name)
			fmt.Fprintf(&equal, " && %s.Equal(%s.%s,%s.%s)", o.use("slices"), a, f.name, b, f.name)
			continue
		default:
			return fmt.Errorf("%s: unsupported query type %s", f.pos, f.typ)
		}
		o.printf("%s:%s.%s(%q,%s),\n", f.name, q, method, f.key, def)
		fmt.Fprintf(&encode, "%s.%sOmit(%q,%s.%s,%s)\n", w, method, f.key, v, f.name, def)
		fmt.Fprintf(&equal, " && %s.%s==%s.%s", a, f.name, b, f.name)
	}
	o.printf("}},\nEncode:func(%s %s,%s *%s.QueryWriter){\n%s},\n", v, m.name, w, rt, encode.String())
	o.printf("Equal:func(%s,%s %s) bool {return %s},\n}\n\n", a, b, m.name, equal.String())
	return nil
}
