package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/build"
	"go/token"
	"go/types"
	"math"
	"strconv"
	"strings"
	"unicode"
)

func parseToolDirective(pos token.Position, text string) (name, desc string, err error) {
	rest := strings.TrimSpace(strings.TrimPrefix(text, "tool"))
	seen := map[string]bool{}
	for rest != "" {
		key, afterEq, ok := strings.Cut(rest, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \t") {
			return "", "", fmt.Errorf("%s: invalid tool directive option in %q (expected name=... or desc=...)", pos, text)
		}
		if seen[key] {
			return "", "", fmt.Errorf("%s: duplicate tool directive option %q", pos, key)
		}
		seen[key] = true
		afterEq = strings.TrimLeft(afterEq, " \t")
		if afterEq == "" {
			return "", "", fmt.Errorf("%s: empty value for tool directive option %q", pos, key)
		}
		var val string
		if afterEq[0] == '"' || afterEq[0] == '`' {
			quoted, qErr := strconv.QuotedPrefix(afterEq)
			if qErr != nil {
				return "", "", fmt.Errorf("%s: invalid quoted %s in tool directive: %w", pos, key, qErr)
			}
			val, qErr = strconv.Unquote(quoted)
			if qErr != nil {
				return "", "", fmt.Errorf("%s: %w", pos, qErr)
			}
			rest = strings.TrimSpace(afterEq[len(quoted):])
		} else {
			end := strings.IndexAny(afterEq, " \t")
			if end < 0 {
				val = afterEq
				rest = ""
			} else {
				val = afterEq[:end]
				rest = strings.TrimSpace(afterEq[end:])
			}
		}
		switch key {
		case "name":
			if strings.TrimSpace(val) == "" || strings.ContainsAny(val, " \t\r\n") {
				return "", "", fmt.Errorf("%s: invalid tool name %q", pos, val)
			}
			name = val
		case "desc":
			desc = strings.TrimSpace(val)
		default:
			return "", "", fmt.Errorf("%s: unknown tool directive option %q", pos, key)
		}
	}
	return name, desc, nil
}

func (o *output) tool(p *sourcePackage, m *model, toolNames map[string]token.Position) error {
	nameConst := m.name + "ToolName"
	schemaVar := m.name + "ToolSchema"
	if err := o.declare(m, nameConst, schemaVar, "string"); err != nil {
		return err
	}

	toolName := m.pattern
	if toolName == "" {
		toolName = toSnakeCase(m.name)
	}
	if prev := toolNames[toolName]; prev.IsValid() {
		return fmt.Errorf("%s: duplicate tool name %q (previously declared at %s)", m.pos, toolName, prev)
	}
	toolNames[toolName] = m.pos

	desc := m.search
	if desc == "" {
		desc = extractCommentText(m.doc)
	}

	obj := o.pkg.Scope().Lookup(m.name)
	named, _ := obj.Type().(*types.Named)
	st := obj.Type().Underlying().(*types.Struct)
	astStruct, _ := p.decls[m.name].Type.(*ast.StructType)

	visiting := map[*types.Named]bool{}
	if named != nil {
		visiting[named] = true
	}
	rootSchema, err := buildStructSchema(p, o.pkg, m.pos, st, astStruct, visiting)
	if err != nil {
		return err
	}

	var rawBuf bytes.Buffer
	rootSchema.writeJSON(&rawBuf)
	schemaBytes := rawBuf.Bytes()

	jsonPkg := o.use("encoding/json")
	o.printf("const %s = %q\n\n", nameConst, toolName)
	if bytes.IndexByte(schemaBytes, '`') < 0 {
		o.printf("var %s = %s.RawMessage(`%s`)\n\n", schemaVar, jsonPkg, schemaBytes)
	} else {
		o.printf("var %s = %s.RawMessage(%q)\n\n", schemaVar, jsonPkg, string(schemaBytes))
	}
	o.printf("func (%s) ToolMetadata() (string, string) {\n\treturn %s, %q\n}\n\n", m.name, nameConst, desc)
	o.printf("func (%s) ToolSchema() %s.RawMessage {\n\treturn %s\n}\n\n", m.name, jsonPkg, schemaVar)
	return nil
}

type schemaProp struct {
	name   string
	schema *schemaNode
}

type schemaNode struct {
	typ             string
	nullable        bool
	description     string
	format          string
	contentEncoding string
	enumRaw         []string // Pre-encoded JSON literals
	props           []schemaProp
	required        []string
	items           *schemaNode
	additionalProps *schemaNode // Non-nil for map[string]V
	closedObject    bool        // True for structs (additionalProperties: false)
}

func (n *schemaNode) writeJSON(buf *bytes.Buffer) {
	buf.WriteByte('{')
	needComma := false
	comma := func() {
		if needComma {
			buf.WriteByte(',')
		}
		needComma = true
	}

	if n.typ != "" {
		comma()
		buf.WriteString(`"type":`)
		if n.nullable {
			buf.WriteByte('[')
			writeJSONString(buf, n.typ)
			buf.WriteString(`,"null"]`)
		} else {
			writeJSONString(buf, n.typ)
		}
	}
	if n.description != "" {
		comma()
		buf.WriteString(`"description":`)
		writeJSONString(buf, n.description)
	}
	if n.format != "" {
		comma()
		buf.WriteString(`"format":`)
		writeJSONString(buf, n.format)
	}
	if n.contentEncoding != "" {
		comma()
		buf.WriteString(`"contentEncoding":`)
		writeJSONString(buf, n.contentEncoding)
	}
	if len(n.enumRaw) > 0 {
		comma()
		buf.WriteString(`"enum":[`)
		hasNull := false
		for i, lit := range n.enumRaw {
			if i > 0 {
				buf.WriteByte(',')
			}
			if lit == "null" {
				hasNull = true
			}
			buf.WriteString(lit)
		}
		if n.nullable && !hasNull {
			buf.WriteString(`,null`)
		}
		buf.WriteByte(']')
	}
	if n.typ == "object" && n.closedObject {
		comma()
		buf.WriteString(`"properties":{`)
		for i, p := range n.props {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJSONString(buf, p.name)
			buf.WriteByte(':')
			p.schema.writeJSON(buf)
		}
		buf.WriteByte('}')
		if len(n.required) > 0 {
			comma()
			buf.WriteString(`"required":[`)
			for i, r := range n.required {
				if i > 0 {
					buf.WriteByte(',')
				}
				writeJSONString(buf, r)
			}
			buf.WriteByte(']')
		}
		comma()
		buf.WriteString(`"additionalProperties":false`)
	}
	if n.items != nil {
		comma()
		buf.WriteString(`"items":`)
		n.items.writeJSON(buf)
	}
	if n.additionalProps != nil {
		comma()
		buf.WriteString(`"additionalProperties":`)
		n.additionalProps.writeJSON(buf)
	}
	buf.WriteByte('}')
}

func writeJSONString(buf *bytes.Buffer, s string) {
	b, _ := json.Marshal(s)
	buf.Write(b)
}

type astFieldInfo struct {
	pos  token.Position
	tags map[string]string
	desc string
}

func collectASTFields(p *sourcePackage, st *ast.StructType) ([]astFieldInfo, error) {
	if st == nil || st.Fields == nil {
		return nil, nil
	}
	var out []astFieldInfo
	for _, node := range st.Fields.List {
		pos := p.fset.Position(node.Pos())
		tags, err := parseTags(node.Tag)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pos, err)
		}
		desc := extractCommentText(node.Doc)
		if desc == "" {
			desc = extractCommentText(node.Comment)
		}
		if len(node.Names) == 0 {
			out = append(out, astFieldInfo{pos: pos, tags: tags, desc: desc})
			continue
		}
		for _, id := range node.Names {
			out = append(out, astFieldInfo{pos: p.fset.Position(id.Pos()), tags: tags, desc: desc})
		}
	}
	return out, nil
}

func buildStructSchema(
	p *sourcePackage,
	curPkg *types.Package,
	fallbackPos token.Position,
	st *types.Struct,
	astSt *ast.StructType,
	visiting map[*types.Named]bool,
) (*schemaNode, error) {
	astFields, err := collectASTFields(p, astSt)
	if err != nil {
		return nil, err
	}

	node := &schemaNode{
		typ:          "object",
		closedObject: true,
	}
	seenProps := map[string]token.Position{}

	for i := range st.NumFields() {
		fVar := st.Field(i)
		fPos := fallbackPos
		var tags map[string]string
		var commentDesc string

		if i < len(astFields) {
			fPos = astFields[i].pos
			tags = astFields[i].tags
			commentDesc = astFields[i].desc
		} else {
			if fVar.Pos().IsValid() {
				fPos = p.fset.Position(fVar.Pos())
			}
			var tagErr error
			tags, tagErr = parseRawStructTag(st.Tag(i))
			if tagErr != nil {
				return nil, fmt.Errorf("%s: %s: %w", fPos, fVar.Name(), tagErr)
			}
		}

		if fVar.Embedded() {
			return nil, fmt.Errorf("%s: %s: embedded struct fields are not supported in //mygostack:tool", fPos, fVar.Name())
		}
		if !fVar.Exported() {
			continue
		}

		jsonTag := tags["json"]
		if jsonTag == "-" {
			continue
		}
		propName, omitEmpty, err := parseJSONFieldTag(jsonTag, fVar.Name())
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", fPos, fVar.Name(), err)
		}
		if prev, dup := seenProps[propName]; dup {
			return nil, fmt.Errorf("%s: %s: duplicate JSON property %q (previously at %s)", fPos, fVar.Name(), propName, prev)
		}
		seenProps[propName] = fPos

		tOpts, err := parseToolFieldTag(tags["tool"])
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", fPos, fVar.Name(), err)
		}

		fieldSchema, isPtr, scalarType, err := buildTypeSchema(p, curPkg, fPos, fVar.Type(), visiting)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", fPos, fVar.Name(), err)
		}

		desc := commentDesc
		if tOpts.hasDesc {
			desc = tOpts.desc
		}
		if desc != "" {
			fieldSchema.description = desc
		}

		if len(tOpts.enums) > 0 {
			enumLits, eErr := encodeEnumLiterals(fVar.Type(), scalarType, tOpts.enums)
			if eErr != nil {
				return nil, fmt.Errorf("%s: %s: %w", fPos, fVar.Name(), eErr)
			}
			fieldSchema.enumRaw = enumLits
		}

		req := !isPtr && !omitEmpty
		if tOpts.forceOptional {
			req = false
		}
		if tOpts.forceRequired {
			req = true
		}

		node.props = append(node.props, schemaProp{name: propName, schema: fieldSchema})
		if req {
			node.required = append(node.required, propName)
		}
	}
	return node, nil
}

func buildTypeSchema(
	p *sourcePackage,
	curPkg *types.Package,
	pos token.Position,
	t types.Type,
	visiting map[*types.Named]bool,
) (node *schemaNode, isPtr bool, scalarBasic *types.Basic, err error) {
	t = types.Unalias(t)
	for {
		ptr, ok := t.(*types.Pointer)
		if !ok {
			break
		}
		isPtr = true
		t = types.Unalias(ptr.Elem())
	}

	if isNamed(t, "encoding/json", "RawMessage") {
		return &schemaNode{}, isPtr, nil, nil
	}
	if isNamed(t, "time", "Time") {
		return &schemaNode{typ: "string", nullable: isPtr, format: "date-time"}, isPtr, nil, nil
	}

	var named *types.Named
	var nestedAST *ast.StructType
	if n, ok := t.(*types.Named); ok {
		named = n
		if n.Obj().Pkg() == curPkg {
			if spec := p.decls[n.Obj().Name()]; spec != nil {
				nestedAST, _ = spec.Type.(*ast.StructType)
			}
		}
	}

	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch {
		case u.Kind() == types.Bool:
			return &schemaNode{typ: "boolean", nullable: isPtr}, isPtr, u, nil
		case u.Kind() == types.String:
			return &schemaNode{typ: "string", nullable: isPtr}, isPtr, u, nil
		case u.Info()&types.IsInteger != 0 && u.Kind() != types.Uintptr:
			return &schemaNode{typ: "integer", nullable: isPtr}, isPtr, u, nil
		case u.Info()&types.IsFloat != 0:
			return &schemaNode{typ: "number", nullable: isPtr}, isPtr, u, nil
		default:
			return nil, false, nil, fmt.Errorf("unsupported field type %s", t)
		}

	case *types.Slice:
		elem := types.Unalias(u.Elem())
		if b, ok := elem.(*types.Basic); ok && b.Kind() == types.Byte {
			return &schemaNode{typ: "string", nullable: isPtr, contentEncoding: "base64"}, isPtr, nil, nil
		}
		itemSchema, _, _, err := buildTypeSchema(p, curPkg, pos, u.Elem(), visiting)
		if err != nil {
			return nil, false, nil, err
		}
		return &schemaNode{typ: "array", nullable: isPtr, items: itemSchema}, isPtr, nil, nil

	case *types.Array:
		itemSchema, _, _, err := buildTypeSchema(p, curPkg, pos, u.Elem(), visiting)
		if err != nil {
			return nil, false, nil, err
		}
		return &schemaNode{typ: "array", nullable: isPtr, items: itemSchema}, isPtr, nil, nil

	case *types.Map:
		keyBasic, ok := u.Key().Underlying().(*types.Basic)
		if !ok || keyBasic.Kind() != types.String {
			return nil, false, nil, fmt.Errorf("map key must be a string type, got %s", u.Key())
		}
		valSchema, _, _, err := buildTypeSchema(p, curPkg, pos, u.Elem(), visiting)
		if err != nil {
			return nil, false, nil, err
		}
		return &schemaNode{typ: "object", nullable: isPtr, additionalProps: valSchema}, isPtr, nil, nil

	case *types.Struct:
		if named != nil {
			if visiting[named] {
				return nil, false, nil, fmt.Errorf("recursive struct type %s is not supported", named.Obj().Name())
			}
			visiting[named] = true
			defer delete(visiting, named)
		}
		stNode, err := buildStructSchema(p, curPkg, pos, u, nestedAST, visiting)
		if err != nil {
			return nil, false, nil, err
		}
		stNode.nullable = isPtr
		return stNode, isPtr, nil, nil

	default:
		return nil, false, nil, fmt.Errorf("unsupported field type %s", t)
	}
}

func parseJSONFieldTag(tag, defaultName string) (name string, omitEmpty bool, err error) {
	if tag == "" {
		return defaultName, false, nil
	}
	head, opts, hasOpts := strings.Cut(tag, ",")
	if head == "" {
		name = defaultName
	} else {
		name = head
	}
	if !hasOpts {
		return name, false, nil
	}
	for opt := range strings.SplitSeq(opts, ",") {
		switch opt {
		case "omitempty", "omitzero":
			omitEmpty = true
		case "":
		default:
			return "", false, fmt.Errorf("unsupported json tag option %q", opt)
		}
	}
	return name, omitEmpty, nil
}

type toolFieldOpts struct {
	desc          string
	hasDesc       bool
	enums         []string
	forceOptional bool
	forceRequired bool
}

func parseToolFieldTag(raw string) (toolFieldOpts, error) {
	var out toolFieldOpts
	if strings.TrimSpace(raw) == "" {
		return out, nil
	}
	seen := map[string]bool{}
	s := strings.TrimSpace(raw)
	for s != "" {
		var tokenStr string
		if strings.HasPrefix(s, "desc='") {
			end := strings.IndexByte(s[6:], '\'')
			if end < 0 {
				return out, fmt.Errorf("unterminated single-quoted desc in tool tag %q", raw)
			}
			if seen["desc"] {
				return out, fmt.Errorf("duplicate tool tag option \"desc\"")
			}
			seen["desc"] = true
			out.desc = s[6 : 6+end]
			out.hasDesc = true
			rest := strings.TrimSpace(s[6+end+1:])
			if rest != "" {
				after, ok := strings.CutPrefix(rest, ",")
				if !ok {
					return out, fmt.Errorf("invalid tool tag syntax near %q", rest)
				}
				s = strings.TrimSpace(after)
			} else {
				s = ""
			}
			continue
		}

		comma := strings.IndexByte(s, ',')
		if comma < 0 {
			tokenStr = strings.TrimSpace(s)
			s = ""
		} else {
			tokenStr = strings.TrimSpace(s[:comma])
			s = strings.TrimSpace(s[comma+1:])
		}
		if tokenStr == "" {
			return out, fmt.Errorf("empty option in tool tag %q", raw)
		}

		key, val, hasVal := strings.Cut(tokenStr, "=")
		key = strings.TrimSpace(key)
		if seen[key] {
			return out, fmt.Errorf("duplicate tool tag option %q", key)
		}
		seen[key] = true

		switch key {
		case "desc":
			if !hasVal {
				return out, fmt.Errorf("tool tag option \"desc\" requires a value")
			}
			out.desc = strings.TrimSpace(val)
			out.hasDesc = true
		case "enum":
			if !hasVal || strings.TrimSpace(val) == "" {
				return out, fmt.Errorf("tool tag option \"enum\" requires pipe-separated values")
			}
			for item := range strings.SplitSeq(val, "|") {
				if item == "" {
					return out, fmt.Errorf("empty enum item in %q", val)
				}
				out.enums = append(out.enums, item)
			}
		case "optional":
			if hasVal {
				return out, fmt.Errorf("tool tag option \"optional\" takes no value")
			}
			out.forceOptional = true
		case "required":
			if hasVal {
				return out, fmt.Errorf("tool tag option \"required\" takes no value")
			}
			out.forceRequired = true
		default:
			return out, fmt.Errorf("unknown tool tag option %q", key)
		}
	}
	if out.forceOptional && out.forceRequired {
		return out, fmt.Errorf("tool tag cannot specify both \"optional\" and \"required\"")
	}
	return out, nil
}

func encodeEnumLiterals(fieldType types.Type, basic *types.Basic, items []string) ([]string, error) {
	if basic == nil || basic.Kind() == types.Bool {
		return nil, fmt.Errorf("enum requires a string, integer, or float field (got %s)", fieldType)
	}
	bits := int(types.SizesFor("gc", build.Default.GOARCH).Sizeof(basic)) * 8
	out := make([]string, 0, len(items))
	for _, raw := range items {
		switch {
		case basic.Kind() == types.String:
			b, _ := json.Marshal(raw)
			out = append(out, string(b))
		case basic.Info()&types.IsUnsigned != 0:
			u, err := strconv.ParseUint(raw, 10, bits)
			if err != nil {
				return nil, fmt.Errorf("invalid unsigned integer enum value %q", raw)
			}
			out = append(out, strconv.FormatUint(u, 10))
		case basic.Info()&types.IsInteger != 0:
			n, err := strconv.ParseInt(raw, 10, bits)
			if err != nil {
				return nil, fmt.Errorf("invalid integer enum value %q", raw)
			}
			out = append(out, strconv.FormatInt(n, 10))
		case basic.Info()&types.IsFloat != 0:
			f, err := strconv.ParseFloat(raw, bits)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, fmt.Errorf("invalid float enum value %q", raw)
			}
			out = append(out, strconv.FormatFloat(f, 'g', -1, bits))
		}
	}
	return out, nil
}

func extractCommentText(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}
	var lines []string
	for _, c := range cg.List {
		t := c.Text
		if strings.HasPrefix(t, "//") {
			t = strings.TrimPrefix(t, "//")
			if strings.HasPrefix(t, "mygostack:") || strings.HasPrefix(t, "go:generate") {
				continue
			}
			t = strings.TrimSpace(t)
			if t != "" {
				lines = append(lines, t)
			}
		} else if strings.HasPrefix(t, "/*") {
			t = strings.TrimSuffix(strings.TrimPrefix(t, "/*"), "*/")
			for line := range strings.SplitSeq(t, "\n") {
				line = strings.TrimSpace(line)
				if line != "" {
					lines = append(lines, line)
				}
			}
		}
	}
	return strings.Join(lines, " ")
}

func toSnakeCase(s string) string {
	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) {
			if i > 0 {
				prev := runes[i-1]
				nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
				if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
					b.WriteByte('_')
				}
			}
			b.WriteRune(unicode.ToLower(r))
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
