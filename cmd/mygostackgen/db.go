package main

import (
	"fmt"
	"go/token"
	"go/types"
	"strings"
)

type relation struct {
	constant string
	key      types.Type
	pos      token.Position
}

type repository struct {
	*output
	name, db, sql string
	queries       types.Type
	tables        map[string]relation
	methods       map[string]token.Position
}

func (o *output) database(p *sourcePackage, m *model, tables map[string]relation) error {
	name := m.name + "Repo"
	if err := o.declare(m, name, "New"+name, "error", "nil"); err != nil {
		return err
	}
	r := repository{output: o, name: name, db: o.use("github.com/Cyenoch/mygostack/db"), sql: o.use("database/sql"), tables: map[string]relation{}, methods: map[string]token.Position{}}
	st := o.pkg.Scope().Lookup(m.name).Type().Underlying().(*types.Struct)
	var methods []field
	err := p.structFields(m, func(f field, i int) error {
		t := st.Field(i).Type()
		tag := f.tags["db"]
		if f.name == "Queries" {
			q := o.pkg.Scope().Lookup("Queries")
			if q == nil || !types.Identical(t, types.NewPointer(q.Type())) || tag != "" {
				return fmt.Errorf("expected *Queries from this package")
			}
			r.queries = t
			return nil
		}
		if table, ok := strings.CutPrefix(tag, "table="); ok {
			if table == "" || strings.ContainsAny(table, ",= \t\n") || r.tables[table].key != nil {
				return fmt.Errorf("invalid or duplicate table %q", table)
			}
			if !validKey(t) {
				return fmt.Errorf("expected comparable table key, got %s", t)
			}
			if prev, ok := tables[table]; ok && !types.Identical(prev.key, t) {
				return fmt.Errorf("table %q key %s conflicts with %s at %s", table, t, prev.key, prev.pos)
			}
			constant := m.name + f.name + "Table"
			if err := o.declare(m, constant); err != nil {
				return err
			}
			r.tables[table] = relation{constant, t, f.pos}
			tables[table] = r.tables[table]
			o.printf("const %s = %q\n", constant, table)
			return nil
		}
		methods = append(methods, f)
		return nil
	})
	if err != nil {
		return err
	}
	if r.queries == nil || len(methods) == 0 {
		return fmt.Errorf("%s: expected Queries *Queries and at least one method", m.pos)
	}
	o.printf(`
type %[1]s struct {
    pool *%[2]s.DB
    queries *Queries
    hub *%[3]s.Hub
}

func New%[1]s(pool *%[2]s.DB,q *Queries,hub *%[3]s.Hub) *%[1]s {
    return &%[1]s{pool,q,hub}
}

`, name, r.sql, r.db)
	for _, f := range methods {
		if strings.HasPrefix(f.tags["db"], "read,") {
			if err := o.declare(m, "bool"); err != nil {
				return err
			}
		}
		decl, _, _ := types.LookupFieldOrMethod(st, false, o.pkg, f.name)
		if err := r.method(f, decl.Type()); err != nil {
			return fmt.Errorf("%s: %s: %w", f.pos, f.name, err)
		}
	}
	return nil
}

func validKey(t types.Type) bool {
	return types.Comparable(t) && !types.IsInterface(t) && t.Underlying() != types.Typ[types.Invalid]
}

func (r *repository) signature(name string) *types.Signature {
	fn, index, _ := types.LookupFieldOrMethod(r.queries, false, r.pkg, name)
	if method, ok := fn.(*types.Func); ok && len(index) == 1 {
		return method.Signature()
	}
	return nil
}

func (r *repository) method(f field, decl types.Type) error {
	parts := strings.Split(f.tags["db"], ",")
	if len(parts) < 2 || (parts[0] != "read" && parts[0] != "write") {
		return fmt.Errorf("expected read or write with explicit scope")
	}
	read := parts[0] == "read"
	name := f.name
	if read {
		name = "Use" + name
	}
	if prev := r.methods[name]; prev.IsValid() {
		return fmt.Errorf("generated method %s conflicts with %s", name, prev)
	}
	r.methods[name] = f.pos
	sig := r.signature(f.name)
	if sig == nil {
		return fmt.Errorf("missing Queries.%s", f.name)
	}
	args, results := sig.Params(), sig.Results()
	if !types.Identical(sig, decl) || sig.Variadic() || args.Len() == 0 || !isNamed(args.At(0).Type(), "context", "Context") || results.Len() < 1 || results.Len() > 2 || !types.Identical(results.At(results.Len()-1).Type(), types.Universe.Lookup("error").Type()) {
		return fmt.Errorf("expected matching Queries.%s signature with context.Context and final error, got %s", f.name, sig)
	}
	if read && (results.Len() != 2 || args.Len() > 2 || args.Len() == 2 && !validKey(args.At(1).Type())) {
		return fmt.Errorf("read requires (context.Context[, comparable key]) (T, error)")
	}
	// Resolve imported types before allocating any names in the method body.
	params := make([]string, args.Len()-1)
	for i := range params {
		params[i] = r.typeName(args.At(i + 1).Type())
	}
	var result string
	if results.Len() == 2 {
		result = r.typeName(results.At(0).Type())
	}
	dep, err := r.dependency(parts[1:], args, read)
	if err != nil {
		return err
	}
	if read {
		r.read(f.name, params, result, dep)
		return nil
	}
	withTx := r.signature("WithTx")
	if withTx == nil || withTx.Variadic() || withTx.Params().Len() != 1 || withTx.Results().Len() != 1 || !types.Identical(withTx.Results().At(0).Type(), r.queries) {
		return fmt.Errorf("expected Queries.WithTx(*sql.Tx) *Queries")
	}
	ptr, ok := types.Unalias(withTx.Params().At(0).Type()).(*types.Pointer)
	if !ok || !isNamed(ptr.Elem(), "database/sql", "Tx") {
		return fmt.Errorf("expected Queries.WithTx(*sql.Tx) *Queries")
	}
	r.write(f.name, params, result, dep)
	return nil
}

type dependency struct {
	arg, expr string
}

func (r *repository) dependency(scope []string, args *types.Tuple, read bool) (dependency, error) {
	if len(scope) == 1 && scope[0] == "all" && !read {
		return dependency{}, nil
	}
	kind, name, _ := strings.Cut(scope[0], "=")
	if kind != "row" && kind != "table" || len(scope) > 2 || kind == "table" && len(scope) != 1 {
		return dependency{}, fmt.Errorf("invalid scope %q", scope)
	}
	t, ok := r.tables[name]
	if !ok {
		return dependency{}, fmt.Errorf("unknown table %q", name)
	}
	table := fmt.Sprintf("%s.NewTable[%s](%s)", r.db, r.typeName(t.key), t.constant)
	if kind == "table" {
		return dependency{arg: "_", expr: table + ".All()"}, nil
	}
	if args.Len() != 2 {
		return dependency{}, fmt.Errorf("row scope requires one argument")
	}
	key := args.At(1).Type()
	arg := r.available("arg1")
	expr := arg
	if len(scope) == 2 {
		field, ok := strings.CutPrefix(scope[1], "key=")
		if !ok || !token.IsIdentifier(field) || field == "_" {
			return dependency{}, fmt.Errorf("expected key=Field")
		}
		obj, index, _ := types.LookupFieldOrMethod(key, false, r.pkg, field)
		v, ok := obj.(*types.Var)
		if !ok || !v.IsField() || len(index) != 1 {
			return dependency{}, fmt.Errorf("unknown key field %s", field)
		}
		key = v.Type()
		expr += "." + field
	}
	if !types.Identical(key, t.key) {
		return dependency{}, fmt.Errorf("row key %s must match %s key %s", key, name, t.key)
	}
	return dependency{arg: arg, expr: table + ".Row(" + expr + ")"}, nil
}

func (r *repository) read(name string, params []string, result string, dep dependency) {
	ui := r.use("github.com/egoist/mygo/ui")
	key, typ, source := "", "struct{}", "func() struct{} {return struct{}{}}"
	recv, win, active := r.available("r"), r.available("win"), r.available("active")
	run := recv + ".queries." + name
	if len(params) == 1 {
		typ = params[0]
		source = r.available("key")
		key = source + " func() " + typ + ","
	} else {
		ctx := r.available("ctx")
		run = fmt.Sprintf("func(%s %s.Context,_ struct{})(%s,error){return %s(%s)}", ctx, r.use("context"), result, run, ctx)
	}
	r.printf("func (%s *%s) Use%s(%s *%s.Context,%s %s ...%s.Reader[bool]) *%s.Live[%s] {\n", recv, r.name, name, win, ui, key, active, ui, r.db, result)
	r.printf("return %s.UseLive(%s,%s.hub,%s,func(%s %s) %s.Dependency {return %s}, %s,%s...)\n}\n\n", r.db, win, recv, source, dep.arg, typ, r.db, dep.expr, run, active)
}

func (r *repository) write(name string, params []string, resultType string, dep dependency) {
	recv, ctx := r.available("r"), r.available("ctx")
	tx, changes := r.available("tx"), r.available("changes")
	result, errName := r.available("result"), r.available("err")
	r.printf("func (%s *%s) %s(%s %s.Context", recv, r.name, name, ctx, r.use("context"))
	call := recv + ".queries.WithTx(" + tx + ")." + name + "(" + ctx
	for i, typ := range params {
		arg := dep.arg
		if arg == "" || arg == "_" {
			arg = r.available(fmt.Sprintf("arg%d", i+1))
		}
		r.printf(",%s %s", arg, typ)
		call += "," + arg
	}
	call += ")"
	hasResult := resultType != ""
	if hasResult {
		r.printf(") (%s,error) {\nvar %s %s\n", resultType, result, resultType)
	} else {
		r.printf(") error {\n")
	}
	r.printf("%s:=%s.Tx(%s,%s.pool,%s.hub,func(%s *%s.Tx,%s *%s.Changes)error{\n", errName, r.use("github.com/Cyenoch/mygostack/db/sqltx"), ctx, recv, recv, tx, r.sql, changes, r.db)
	if hasResult {
		value := r.available("v")
		r.printf("%s,%s:=%s\nif %s!=nil{return %s}\n%s=%s\n", value, errName, call, errName, errName, result, value)
	} else {
		r.printf("if %s:=%s;%s!=nil{return %s}\n", errName, call, errName, errName)
	}
	if dep.expr == "" {
		r.printf("%s.TouchAll()\n", changes)
	} else {
		r.printf("%s.Touch(%s)\n", changes, dep.expr)
	}
	r.printf("return nil\n})\n")
	if hasResult {
		zero := r.available("zero")
		r.printf("if %s!=nil{var %s %s;return %s,%s}\nreturn %s,nil\n", errName, zero, resultType, zero, errName, result)
	} else {
		r.printf("return %s\n", errName)
	}
	r.printf("}\n\n")
}
