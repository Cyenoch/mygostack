package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
)

// MutantKind categorizes each AST fault-injection operator.
type MutantKind string

const (
	KindRelational  MutantKind = "relational"
	KindLogical     MutantKind = "logical"
	KindArithmetic  MutantKind = "arithmetic"
	KindIfInvert    MutantKind = "if-invert"
	KindGuardBypass MutantKind = "guard-bypass"
)

// MutantSite records the source coordinates and rewrite metadata of one mutant ID.
type MutantSite struct {
	ID         int // 1-based mutant ID (0 is baseline)
	IfID       int // >= 0 when inside or owning an IfStmt condition; -1 otherwise
	Kind       MutantKind
	File       string // base or relative filename for display
	AbsFile    string
	Line       int
	Col        int
	OpDesc     string // e.g. "< -> <=" or "guard -> bypass"
	Snippet    string // single-line source context
	IsBoolSite bool   // true when siteBits tracks bit 1 (true) & bit 2 (false)
}

type instrumentedFile struct {
	origAbsPath string
	content     []byte
}

type packageSchemata struct {
	files   []instrumentedFile
	mutants []MutantSite
	ifCount int
}

// buildPackageSchemata parses non-test Go files in dir and builds one unified mutant-schemata overlay set.
func buildPackageSchemata(pkgName, importPath, dir string, goFiles []string, fileFilter string, maxMutants int) (*packageSchemata, error) {
	fset := token.NewFileSet()
	type parsedUnit struct {
		name string
		abs  string
		src  []byte
		ast  *ast.File
	}

	var units []parsedUnit
	constNames := map[string]bool{
		"true":  true,
		"false": true,
		"iota":  true,
		"nil":   true,
	}

	for _, name := range goFiles {
		abs := filepath.Join(dir, name)
		af, err := parser.ParseFile(fset, abs, nil, parser.ParseComments)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", abs, err)
		}
		collectConstNames(af, constNames)
		if name == "doc.go" || isGeneratedFile(af) {
			continue
		}
		if fileFilter != "" && !strings.Contains(name, fileFilter) && !strings.Contains(abs, fileFilter) {
			continue
		}
		src, err := readSourceBytes(abs)
		if err != nil {
			return nil, err
		}
		units = append(units, parsedUnit{name: name, abs: abs, src: src, ast: af})
	}

	b := &schemataBuilder{
		fset:       fset,
		constNames: constNames,
		maxMutants: maxMutants,
		curIfID:    -1,
	}

	var outFiles []instrumentedFile
	for _, u := range units {
		b.fileName = u.name
		b.absFile = u.abs
		b.src = u.src
		b.lines = bytes.Split(u.src, []byte("\n"))
		b.baseOffset = fset.File(u.ast.Pos()).Base()

		rewritten := b.instrumentASTFile(u.ast)
		// Sanity-parse the instrumented source to guarantee valid Go syntax before invoking go test -c.
		if _, err := parser.ParseFile(token.NewFileSet(), u.name, rewritten, 0); err != nil {
			return nil, fmt.Errorf("internal syntax error in instrumented %s: %w", u.name, err)
		}
		outFiles = append(outFiles, instrumentedFile{
			origAbsPath: u.abs,
			content:     rewritten,
		})
	}

	// Emit virtual runtime helper file and virtual end-of-suite telemetry dump test.
	outFiles = append(outFiles,
		instrumentedFile{
			origAbsPath: filepath.Join(dir, "zz_oraclegaps_runtime_gen.go"),
			content:     generateRuntimeSource(pkgName, len(b.mutants)+1, max(b.ifCount, 1)),
		},
		instrumentedFile{
			origAbsPath: filepath.Join(dir, "zz_oraclegaps_gen_test.go"),
			content:     generateDumpTestSource(pkgName, importPath),
		},
	)

	return &packageSchemata{
		files:   outFiles,
		mutants: b.mutants,
		ifCount: b.ifCount,
	}, nil
}

func isGeneratedFile(f *ast.File) bool {
	for _, cg := range f.Comments {
		if cg.Pos() >= f.Package {
			break
		}
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, "// Code generated ") && strings.HasSuffix(c.Text, " DO NOT EDIT.") {
				return true
			}
		}
	}
	return false
}

func collectConstNames(f *ast.File, out map[string]bool) {
	ast.Inspect(f, func(n ast.Node) bool {
		gd, ok := n.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			return true
		}
		for _, spec := range gd.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok {
				for _, ident := range vs.Names {
					if ident.Name != "_" {
						out[ident.Name] = true
					}
				}
			}
		}
		return false
	})
}

type textEdit struct {
	lo, hi int
	repl   string
}

type schemataBuilder struct {
	fset       *token.FileSet
	constNames map[string]bool
	maxMutants int

	fileName   string
	absFile    string
	src        []byte
	lines      [][]byte
	baseOffset int

	curIfID int
	ifCount int
	mutants []MutantSite
}

func (b *schemataBuilder) off(p token.Pos) int {
	return int(p) - b.baseOffset
}

func (b *schemataBuilder) slice(lo, hi int) string {
	return string(b.src[lo:hi])
}

func (b *schemataBuilder) canAddMutant() bool {
	return b.maxMutants <= 0 || len(b.mutants) < b.maxMutants
}

func (b *schemataBuilder) addMutant(pos token.Pos, kind MutantKind, opDesc string, isBool bool) int {
	position := b.fset.Position(pos)
	snippet := ""
	if position.Line >= 1 && position.Line <= len(b.lines) {
		snippet = strings.TrimSpace(string(b.lines[position.Line-1]))
		if len(snippet) > 120 {
			snippet = snippet[:117] + "..."
		}
	}
	id := len(b.mutants) + 1
	b.mutants = append(b.mutants, MutantSite{
		ID:         id,
		IfID:       b.curIfID,
		Kind:       kind,
		File:       b.fileName,
		AbsFile:    b.absFile,
		Line:       position.Line,
		Col:        position.Column,
		OpDesc:     opDesc,
		Snippet:    snippet,
		IsBoolSite: isBool,
	})
	return id
}

func (b *schemataBuilder) instrumentASTFile(f *ast.File) []byte {
	var edits []textEdit
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		bodyStr := b.renderBlock(fn.Body)
		edits = append(edits, textEdit{
			lo:   b.off(fn.Body.Pos()),
			hi:   b.off(fn.Body.End()),
			repl: bodyStr,
		})
	}
	return applyEdits(b.src, 0, len(b.src), edits)
}

func applyEdits(src []byte, baseLo, baseHi int, edits []textEdit) []byte {
	if len(edits) == 0 {
		return src[baseLo:baseHi]
	}
	var out bytes.Buffer
	out.Grow(baseHi - baseLo + len(edits)*32)
	cur := baseLo
	for _, e := range edits {
		out.Write(src[cur:e.lo])
		out.WriteString(e.repl)
		cur = e.hi
	}
	out.Write(src[cur:baseHi])
	return out.Bytes()
}

func (b *schemataBuilder) renderBlock(blk *ast.BlockStmt) string {
	var edits []textEdit
	for _, st := range blk.List {
		b.collectStmtEdits(st, &edits)
	}
	return string(applyEdits(b.src, b.off(blk.Pos()), b.off(blk.End()), edits))
}

func (b *schemataBuilder) collectStmtEdits(st ast.Stmt, edits *[]textEdit) {
	if st == nil {
		return
	}
	switch s := st.(type) {
	case *ast.BlockStmt:
		for _, child := range s.List {
			b.collectStmtEdits(child, edits)
		}
	case *ast.DeclStmt:
		// Never mutate local const or type declarations; local var initializers are runtime expressions.
		gd, ok := s.Decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			return
		}
		for _, spec := range gd.Specs {
			if vs, ok := spec.(*ast.ValueSpec); ok {
				for _, val := range vs.Values {
					b.collectExprEdit(val, false, edits)
				}
			}
		}
	case *ast.IfStmt:
		if s.Init != nil {
			b.collectStmtEdits(s.Init, edits)
		}
		ifID := b.ifCount
		b.ifCount++
		prevIf := b.curIfID
		b.curIfID = ifID
		condStr := b.rewriteExpr(s.Cond, true)
		b.curIfID = prevIf

		var wrappedCond string
		if !containsCallNamed(s.Cond, "recover") {
			isGuard := s.Else == nil && isEarlyReturnBlock(s.Body)
			if isGuard && b.canAddMutant() {
				id := b.addMutant(s.If, KindGuardBypass, "if guard -> bypass early return", true)
				wrappedCond = fmt.Sprintf("__og_guard(%d, %d, bool(%s))", id, ifID, condStr)
			} else if !isTopLevelEqNeq(s.Cond) && b.canAddMutant() {
				id := b.addMutant(s.Cond.Pos(), KindIfInvert, "if cond -> if !(cond)", true)
				wrappedCond = fmt.Sprintf("__og_if_inv(%d, %d, bool(%s))", id, ifID, condStr)
			} else {
				wrappedCond = fmt.Sprintf("__og_if_obs(%d, bool(%s))", ifID, condStr)
			}
		} else {
			wrappedCond = condStr
		}
		*edits = append(*edits, textEdit{
			lo:   b.off(s.Cond.Pos()),
			hi:   b.off(s.Cond.End()),
			repl: wrappedCond,
		})
		b.collectStmtEdits(s.Body, edits)
		if s.Else != nil {
			b.collectStmtEdits(s.Else, edits)
		}
	case *ast.ForStmt:
		if s.Init != nil {
			b.collectStmtEdits(s.Init, edits)
		}
		if s.Cond != nil {
			b.collectExprEdit(s.Cond, false, edits)
		}
		if s.Post != nil {
			b.collectStmtEdits(s.Post, edits)
		}
		b.collectStmtEdits(s.Body, edits)
	case *ast.RangeStmt:
		b.collectExprEdit(s.X, false, edits)
		b.collectStmtEdits(s.Body, edits)
	case *ast.SwitchStmt:
		if s.Init != nil {
			b.collectStmtEdits(s.Init, edits)
		}
		if s.Tag != nil {
			b.collectExprEdit(s.Tag, false, edits)
		}
		for _, raw := range s.Body.List {
			cc, ok := raw.(*ast.CaseClause)
			if !ok {
				continue
			}
			// Only mutate case expressions in tagless switches (switch { case x < y: });
			// tagged switches often switch on compile-time enum constants where mutating duplicates cases.
			if s.Tag == nil {
				for _, ce := range cc.List {
					b.collectExprEdit(ce, false, edits)
				}
			}
			for _, bodySt := range cc.Body {
				b.collectStmtEdits(bodySt, edits)
			}
		}
	case *ast.TypeSwitchStmt:
		if s.Init != nil {
			b.collectStmtEdits(s.Init, edits)
		}
		for _, raw := range s.Body.List {
			if cc, ok := raw.(*ast.CaseClause); ok {
				for _, bodySt := range cc.Body {
					b.collectStmtEdits(bodySt, edits)
				}
			}
		}
	case *ast.SelectStmt:
		for _, raw := range s.Body.List {
			if cc, ok := raw.(*ast.CommClause); ok {
				if cc.Comm != nil {
					b.collectStmtEdits(cc.Comm, edits)
				}
				for _, bodySt := range cc.Body {
					b.collectStmtEdits(bodySt, edits)
				}
			}
		}
	case *ast.ReturnStmt:
		for _, res := range s.Results {
			b.collectExprEdit(res, false, edits)
		}
	case *ast.AssignStmt:
		// Only mutate RHS values (and index expressions on LHS if needed; RHS carries state transitions).
		for _, rhs := range s.Rhs {
			b.collectExprEdit(rhs, false, edits)
		}
	case *ast.ExprStmt:
		b.collectExprEdit(s.X, false, edits)
	case *ast.SendStmt:
		b.collectExprEdit(s.Chan, false, edits)
		b.collectExprEdit(s.Value, false, edits)
	case *ast.GoStmt:
		b.collectExprEdit(s.Call, false, edits)
	case *ast.DeferStmt:
		b.collectExprEdit(s.Call, false, edits)
	case *ast.LabeledStmt:
		b.collectStmtEdits(s.Stmt, edits)
	}
}

func (b *schemataBuilder) collectExprEdit(e ast.Expr, isIfTop bool, edits *[]textEdit) {
	if e == nil {
		return
	}
	lo, hi := b.off(e.Pos()), b.off(e.End())
	orig := b.slice(lo, hi)
	repl := b.rewriteExpr(e, isIfTop)
	if repl != orig {
		*edits = append(*edits, textEdit{lo: lo, hi: hi, repl: repl})
	}
}

func (b *schemataBuilder) rewriteExpr(e ast.Expr, isIfTop bool) string {
	if e == nil {
		return ""
	}
	lo, hi := b.off(e.Pos()), b.off(e.End())

	switch n := e.(type) {
	case *ast.ArrayType, *ast.StructType, *ast.FuncType, *ast.InterfaceType, *ast.MapType, *ast.ChanType:
		// Never mutate type expressions (e.g. [N-1]byte array lengths).
		return b.slice(lo, hi)

	case *ast.ParenExpr:
		inner := b.rewriteExpr(n.X, isIfTop)
		return "(" + inner + ")"

	case *ast.UnaryExpr:
		sub := b.rewriteExpr(n.X, false)
		if n.Op == token.NOT && !isIfTop && !containsCallNamed(n.X, "recover") && b.canAddMutant() {
			id := b.addMutant(n.OpPos, KindLogical, "!x -> x", true)
			return fmt.Sprintf("__og_not(%d, bool(%s))", id, sub)
		}
		var subEdits []textEdit
		if sub != b.slice(b.off(n.X.Pos()), b.off(n.X.End())) {
			subEdits = append(subEdits, textEdit{lo: b.off(n.X.Pos()), hi: b.off(n.X.End()), repl: sub})
		}
		return string(applyEdits(b.src, lo, hi, subEdits))

	case *ast.BinaryExpr:
		if containsCallNamed(n, "recover") {
			return b.slice(lo, hi)
		}
		rx := b.rewriteExpr(n.X, false)
		ry := b.rewriteExpr(n.Y, false)
		bothConst := b.isConstExpr(n.X) && b.isConstExpr(n.Y)

		if !bothConst && b.canAddMutant() {
			switch n.Op {
			case token.EQL:
				id := b.addMutant(n.OpPos, KindRelational, "== -> !=", true)
				return fmt.Sprintf("__og_eq(%d, (%s) == (%s))", id, rx, ry)
			case token.NEQ:
				id := b.addMutant(n.OpPos, KindRelational, "!= -> ==", true)
				return fmt.Sprintf("__og_eq(%d, (%s) != (%s))", id, rx, ry)
			case token.LSS:
				if !containsShift(n.X) && !containsShift(n.Y) {
					id := b.addMutant(n.OpPos, KindRelational, "< -> <=", true)
					return fmt.Sprintf("__og_lt(%d, %s, %s)", id, rx, ry)
				}
			case token.LEQ:
				if !containsShift(n.X) && !containsShift(n.Y) {
					id := b.addMutant(n.OpPos, KindRelational, "<= -> <", true)
					return fmt.Sprintf("__og_le(%d, %s, %s)", id, rx, ry)
				}
			case token.GTR:
				if !containsShift(n.X) && !containsShift(n.Y) {
					id := b.addMutant(n.OpPos, KindRelational, "> -> >=", true)
					return fmt.Sprintf("__og_gt(%d, %s, %s)", id, rx, ry)
				}
			case token.GEQ:
				if !containsShift(n.X) && !containsShift(n.Y) {
					id := b.addMutant(n.OpPos, KindRelational, ">= -> >", true)
					return fmt.Sprintf("__og_ge(%d, %s, %s)", id, rx, ry)
				}
			case token.LAND:
				id := b.addMutant(n.OpPos, KindLogical, "&& -> ||", true)
				return fmt.Sprintf("__og_and(%d, bool(%s), func() bool { return bool(%s) })", id, rx, ry)
			case token.LOR:
				id := b.addMutant(n.OpPos, KindLogical, "|| -> &&", true)
				return fmt.Sprintf("__og_or(%d, bool(%s), func() bool { return bool(%s) })", id, rx, ry)
			case token.SUB:
				if !containsShift(n.X) && !containsShift(n.Y) {
					id := b.addMutant(n.OpPos, KindArithmetic, "- -> +", false)
					return fmt.Sprintf("__og_sub(%d, %s, %s)", id, rx, ry)
				}
			case token.ADD:
				// Only mutate '+' when syntactically guaranteed numeric (never string concatenation).
				if (isNumericAnchor(n.X) || isNumericAnchor(n.Y)) && !containsShift(n.X) && !containsShift(n.Y) {
					id := b.addMutant(n.OpPos, KindArithmetic, "+ -> -", false)
					return fmt.Sprintf("__og_add(%d, %s, %s)", id, rx, ry)
				}
			}
		}

		var childEdits []textEdit
		if rx != b.slice(b.off(n.X.Pos()), b.off(n.X.End())) {
			childEdits = append(childEdits, textEdit{lo: b.off(n.X.Pos()), hi: b.off(n.X.End()), repl: rx})
		}
		if ry != b.slice(b.off(n.Y.Pos()), b.off(n.Y.End())) {
			childEdits = append(childEdits, textEdit{lo: b.off(n.Y.Pos()), hi: b.off(n.Y.End()), repl: ry})
		}
		return string(applyEdits(b.src, lo, hi, childEdits))

	case *ast.CallExpr:
		var childEdits []textEdit
		// Avoid mutating inside type conversions like [8]byte(...) by checking Fun safely.
		b.collectExprEdit(n.Fun, false, &childEdits)
		for _, arg := range n.Args {
			b.collectExprEdit(arg, false, &childEdits)
		}
		return string(applyEdits(b.src, lo, hi, childEdits))

	case *ast.FuncLit:
		if n.Body == nil {
			return b.slice(lo, hi)
		}
		prevIf := b.curIfID
		b.curIfID = -1
		bodyStr := b.renderBlock(n.Body)
		b.curIfID = prevIf
		edits := []textEdit{{lo: b.off(n.Body.Pos()), hi: b.off(n.Body.End()), repl: bodyStr}}
		return string(applyEdits(b.src, lo, hi, edits))

	case *ast.CompositeLit:
		var childEdits []textEdit
		for _, elt := range n.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				// Only mutate value, never map/struct key (which may be a struct field identifier or constant key).
				b.collectExprEdit(kv.Value, false, &childEdits)
			} else {
				b.collectExprEdit(elt, false, &childEdits)
			}
		}
		return string(applyEdits(b.src, lo, hi, childEdits))

	case *ast.IndexExpr:
		var childEdits []textEdit
		b.collectExprEdit(n.X, false, &childEdits)
		b.collectExprEdit(n.Index, false, &childEdits)
		return string(applyEdits(b.src, lo, hi, childEdits))

	case *ast.SliceExpr:
		var childEdits []textEdit
		b.collectExprEdit(n.X, false, &childEdits)
		b.collectExprEdit(n.Low, false, &childEdits)
		b.collectExprEdit(n.High, false, &childEdits)
		b.collectExprEdit(n.Max, false, &childEdits)
		return string(applyEdits(b.src, lo, hi, childEdits))

	case *ast.SelectorExpr:
		var childEdits []textEdit
		b.collectExprEdit(n.X, false, &childEdits)
		return string(applyEdits(b.src, lo, hi, childEdits))

	case *ast.StarExpr:
		var childEdits []textEdit
		b.collectExprEdit(n.X, false, &childEdits)
		return string(applyEdits(b.src, lo, hi, childEdits))
	}

	return b.slice(lo, hi)
}

func (b *schemataBuilder) isConstExpr(e ast.Expr) bool {
	switch n := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		return b.constNames[n.Name]
	case *ast.ParenExpr:
		return b.isConstExpr(n.X)
	case *ast.UnaryExpr:
		return n.Op != token.ARROW && n.Op != token.AND && b.isConstExpr(n.X)
	case *ast.BinaryExpr:
		return b.isConstExpr(n.X) && b.isConstExpr(n.Y)
	default:
		return false
	}
}

func isEarlyReturnBlock(blk *ast.BlockStmt) bool {
	if blk == nil || len(blk.List) != 1 {
		return false
	}
	_, ok := blk.List[0].(*ast.ReturnStmt)
	return ok
}

func isTopLevelEqNeq(e ast.Expr) bool {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	be, ok := e.(*ast.BinaryExpr)
	return ok && (be.Op == token.EQL || be.Op == token.NEQ)
}

func isNumericAnchor(e ast.Expr) bool {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			break
		}
		e = p.X
	}
	switch n := e.(type) {
	case *ast.BasicLit:
		return n.Kind == token.INT || n.Kind == token.FLOAT
	case *ast.CallExpr:
		id, ok := n.Fun.(*ast.Ident)
		return ok && (id.Name == "len" || id.Name == "cap") && len(n.Args) == 1
	default:
		return false
	}
}

func containsShift(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		if be, ok := n.(*ast.BinaryExpr); ok && (be.Op == token.SHL || be.Op == token.SHR) {
			found = true
			return false
		}
		return true
	})
	return found
}

func containsCallNamed(e ast.Expr, name string) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		if ce, ok := n.(*ast.CallExpr); ok {
			if id, ok := ce.Fun.(*ast.Ident); ok && id.Name == name {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func generateRuntimeSource(pkgName string, siteSlots, ifSlots int) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, `package %s

import (
	"cmp"
	"encoding/binary"
	"os"
	"strconv"
	"sync/atomic"
)

var (
	__og_active  int
	__og_sites   [%d]atomic.Uint32
	__og_ifs     [%d]atomic.Uint32
)

func init() {
	if raw := os.Getenv("ORACLEGAPS_MUTANT"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			__og_active = v
		}
	}
}

type __og_num interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr |
		~float32 | ~float64
}

func __og_rec(id int, v bool) bool {
	if __og_active == 0 {
		if v {
			__og_sites[id].Or(1)
		} else {
			__og_sites[id].Or(2)
		}
	}
	return v
}

func __og_eq(id int, v bool) bool {
	__og_rec(id, v)
	if __og_active == id {
		return !v
	}
	return v
}

func __og_not(id int, v bool) bool {
	orig := !v
	__og_rec(id, orig)
	if __og_active == id {
		return v
	}
	return orig
}

func __og_lt[T cmp.Ordered](id int, a, b T) bool {
	__og_rec(id, a < b)
	if __og_active == id {
		return a <= b
	}
	return a < b
}

func __og_le[T cmp.Ordered](id int, a, b T) bool {
	__og_rec(id, a <= b)
	if __og_active == id {
		return a < b
	}
	return a <= b
}

func __og_gt[T cmp.Ordered](id int, a, b T) bool {
	__og_rec(id, a > b)
	if __og_active == id {
		return a >= b
	}
	return a > b
}

func __og_ge[T cmp.Ordered](id int, a, b T) bool {
	__og_rec(id, a >= b)
	if __og_active == id {
		return a > b
	}
	return a >= b
}

func __og_and(id int, lhs bool, rhs func() bool) bool {
	if __og_active == id {
		return lhs || rhs()
	}
	v := lhs && rhs()
	return __og_rec(id, v)
}

func __og_or(id int, lhs bool, rhs func() bool) bool {
	if __og_active == id {
		return lhs && rhs()
	}
	v := lhs || rhs()
	return __og_rec(id, v)
}

func __og_if_obs(ifID int, cond bool) bool {
	if __og_active == 0 {
		if cond {
			__og_ifs[ifID].Or(1)
		} else {
			__og_ifs[ifID].Or(2)
		}
	}
	return cond
}

func __og_if_inv(id, ifID int, cond bool) bool {
	__og_if_obs(ifID, cond)
	__og_rec(id, cond)
	if __og_active == id {
		return !cond
	}
	return cond
}

func __og_guard(id, ifID int, cond bool) bool {
	__og_if_obs(ifID, cond)
	__og_rec(id, cond)
	if __og_active == id {
		return false
	}
	return cond
}

func __og_add[T __og_num](id int, a, b T) T {
	if __og_active == 0 {
		__og_sites[id].Or(3)
	}
	if __og_active == id {
		return a - b
	}
	return a + b
}

func __og_sub[T __og_num](id int, a, b T) T {
	if __og_active == 0 {
		__og_sites[id].Or(3)
	}
	if __og_active == id {
		return a + b
	}
	return a - b
}

func OracleGapsDumpTelemetry() {
	path := os.Getenv("ORACLEGAPS_TELEMETRY")
	if path == "" {
		return
	}
	total := 8 + len(__og_sites) + len(__og_ifs)
	buf := make([]byte, total)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(__og_sites)))
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(__og_ifs)))
	off := 8
	for i := range __og_sites {
		buf[off+i] = byte(__og_sites[i].Load())
	}
	off += len(__og_sites)
	for i := range __og_ifs {
		buf[off+i] = byte(__og_ifs[i].Load())
	}
	_ = os.WriteFile(path, buf, 0o600)
}
`, pkgName, siteSlots, ifSlots)
	return buf.Bytes()
}

func generateDumpTestSource(pkgName, importPath string) []byte {
	if pkgName == "main" {
		return []byte(`package main

import "testing"

func TestOracleZz999999OracleGapsDump(t *testing.T) {
	OracleGapsDumpTelemetry()
}
`)
	}
	return []byte("package " + pkgName + "_test\n\nimport (\n\t\"testing\"\n\t__ogpkg " + strconv.Quote(importPath) + "\n)\n\nfunc TestOracleZz999999OracleGapsDump(t *testing.T) {\n\t__ogpkg.OracleGapsDumpTelemetry()\n}\n")
}
