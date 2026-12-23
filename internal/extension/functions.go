package extension

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FunctionDecl is one typed function declared by an extension in its
// functions module. The declaration is data: the CLI parses it as a
// Lua table literal and never executes extension code to read it.
type FunctionDecl struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Params      []Param   `json:"params,omitempty"`
	Returns     *TypeSpec `json:"returns"`
}

// Param is one named parameter of a declared function.
type Param struct {
	Name string   `json:"name"`
	Type TypeSpec `json:"type"`
}

// Field is one named field of a table type.
type Field struct {
	Name string   `json:"name"`
	Type TypeSpec `json:"type"`
}

// TypeSpec is a declared type. The scalar types are string, integer,
// float, number, and boolean: integer and float are explicit because
// number is ambiguous in typed languages, and number remains for values
// that genuinely accept both. A table type carries named Fields, an
// array type the Items type, and a map type the Values type. Optional
// marks a value that may be absent. Min and Max bound numeric types.
// Name is the explicit generated type name of a table type, overriding
// the field name the SDKs would otherwise use.
type TypeSpec struct {
	Type     string    `json:"type"`
	Optional bool      `json:"optional,omitempty"`
	Fields   []Field   `json:"fields,omitempty"`
	Items    *TypeSpec `json:"items,omitempty"`
	Values   *TypeSpec `json:"values,omitempty"`
	Min      *float64  `json:"min,omitempty"`
	Max      *float64  `json:"max,omitempty"`
	Name     string    `json:"name,omitempty"`
}

// Summary renders the type compactly, for example
// "table{message: string}" or "array<number>?".
func (t TypeSpec) Summary() string {
	var summary string
	switch t.Type {
	case "table":
		if t.Name != "" {
			summary = t.Name
			break
		}
		if len(t.Fields) == 0 {
			summary = "table"
			break
		}
		parts := make([]string, len(t.Fields))
		for i, field := range t.Fields {
			parts[i] = namedSummary(field.Name, field.Type)
		}
		summary = "table{" + strings.Join(parts, ", ") + "}"
	case "array":
		summary = "array"
		if t.Items != nil {
			summary = "array<" + t.Items.Summary() + ">"
		}
	case "map":
		summary = "map"
		if t.Values != nil {
			summary = "map<" + t.Values.Summary() + ">"
		}
	default:
		summary = t.Type
		if t.Min != nil || t.Max != nil {
			summary += "["
			if t.Min != nil {
				summary += formatBound(*t.Min)
			}
			summary += ".."
			if t.Max != nil {
				summary += formatBound(*t.Max)
			}
			summary += "]"
		}
	}
	if t.Optional {
		summary += "?"
	}
	return summary
}

func formatBound(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}

func namedSummary(name string, spec TypeSpec) string {
	if spec.Optional {
		spec.Optional = false
		return name + "?: " + spec.Summary()
	}
	return name + ": " + spec.Summary()
}

// Signature renders the declaration as one line, for example
// "run(message?: string) -> table{message: string}".
func (f FunctionDecl) Signature() string {
	params := make([]string, len(f.Params))
	for i, param := range f.Params {
		params[i] = namedSummary(param.Name, param.Type)
	}
	returns := "void"
	if f.Returns != nil {
		returns = f.Returns.Summary()
	}
	return f.Name + "(" + strings.Join(params, ", ") + ") -> " + returns
}

var identifierPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var luaKeywords = map[string]bool{
	"and": true, "break": true, "do": true, "else": true,
	"elseif": true, "end": true, "false": true, "for": true,
	"function": true, "goto": true, "if": true, "in": true,
	"local": true, "nil": true, "not": true, "or": true,
	"repeat": true, "return": true, "then": true, "true": true,
	"until": true, "while": true,
}

func validDeclarationName(name string) bool {
	return identifierPattern.MatchString(name) && !luaKeywords[name]
}

// ParseFunctions parses a functions declaration: a Lua table literal
// mapping function names to { description, params, returns } tables,
// where params maps names to type specs and returns is a type spec.
// A type spec is "string", "number", or "boolean", or a table with a
// type of string, number, boolean, table, array, or map plus the
// matching optional, fields, items, or values entries. Nothing is
// executed; identifiers, calls, and operators are rejected.
func ParseFunctions(content []byte) ([]FunctionDecl, error) {
	parser := &luaParser{source: string(content)}
	value, err := parser.parseChunk()
	if err != nil {
		return nil, err
	}
	if value.kind != luaTable {
		return nil, fmt.Errorf("functions declaration must return a table of function declarations")
	}
	if len(value.entries) == 0 {
		return nil, fmt.Errorf("functions declaration declares no functions")
	}
	functions := make([]FunctionDecl, 0, len(value.entries))
	for _, entry := range value.entries {
		if entry.key == nil || entry.key.kind != luaString {
			return nil, fmt.Errorf("line %d: functions declaration keys must be function names", entry.line)
		}
		name := entry.key.str
		if !validDeclarationName(name) {
			return nil, fmt.Errorf("line %d: %q is not a valid function name", entry.line, name)
		}
		function, err := parseFunctionDecl(name, entry.value)
		if err != nil {
			return nil, err
		}
		functions = append(functions, function)
	}
	if err := validateExplicitTypeNames(functions); err != nil {
		return nil, err
	}
	return functions, nil
}

// validateExplicitTypeNames rejects one generated type name carrying
// two different table shapes. Reusing the same shape is the point of
// naming it, so identical declarations are accepted.
func validateExplicitTypeNames(functions []FunctionDecl) error {
	shapes := map[string]string{}
	var visit func(TypeSpec) error
	visit = func(spec TypeSpec) error {
		if spec.Name != "" {
			shapeSpec := spec
			shapeSpec.Optional = false
			encoded, err := json.Marshal(shapeSpec)
			if err != nil {
				return err
			}
			if previous, exists := shapes[spec.Name]; exists && previous != string(encoded) {
				return fmt.Errorf(
					"explicit type name %q declares two different table shapes", spec.Name)
			}
			shapes[spec.Name] = string(encoded)
		}
		for _, field := range spec.Fields {
			if err := visit(field.Type); err != nil {
				return err
			}
		}
		if spec.Items != nil {
			if err := visit(*spec.Items); err != nil {
				return err
			}
		}
		if spec.Values != nil {
			if err := visit(*spec.Values); err != nil {
				return err
			}
		}
		return nil
	}
	for _, function := range functions {
		for _, param := range function.Params {
			if err := visit(param.Type); err != nil {
				return err
			}
		}
		if function.Returns != nil {
			if err := visit(*function.Returns); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseFunctionDecl(name string, value luaValue) (FunctionDecl, error) {
	context := fmt.Sprintf("function %q", name)
	fields, order, err := tableFields(value, context)
	if err != nil {
		return FunctionDecl{}, err
	}
	for _, key := range order {
		switch key {
		case "description", "params", "returns":
		default:
			return FunctionDecl{}, fmt.Errorf("%s declares unknown key %q; expected description, params, or returns", context, key)
		}
	}
	function := FunctionDecl{Name: name}
	if description, ok := fields["description"]; ok {
		if description.kind != luaString {
			return FunctionDecl{}, fmt.Errorf("%s description must be a string", context)
		}
		function.Description = description.str
	}
	if params, ok := fields["params"]; ok {
		parsed, err := parseNamedTypes(params, context+" params")
		if err != nil {
			return FunctionDecl{}, err
		}
		for _, field := range parsed {
			function.Params = append(function.Params, Param(field))
		}
	}
	returns, ok := fields["returns"]
	if !ok {
		return FunctionDecl{}, fmt.Errorf("%s must declare returns", context)
	}
	spec, err := parseTypeSpec(returns, context+" returns", 0)
	if err != nil {
		return FunctionDecl{}, err
	}
	function.Returns = &spec
	return function, nil
}

// parseNamedTypes parses a table mapping names to type specs,
// preserving declaration order.
func parseNamedTypes(value luaValue, context string) ([]Field, error) {
	return parseNamedTypesAtDepth(value, context, 0)
}

const maxTypeDepth = 32

func parseTypeSpec(value luaValue, context string, depth int) (TypeSpec, error) {
	if depth > maxTypeDepth {
		return TypeSpec{}, fmt.Errorf("%s nests types too deeply", context)
	}
	switch value.kind {
	case luaString:
		switch value.str {
		case "string", "integer", "float", "number", "boolean":
			return TypeSpec{Type: value.str}, nil
		case "table", "array", "map":
			return TypeSpec{}, fmt.Errorf("%s: type %q needs the table form, for example { type = %q, ... }", context, value.str, value.str)
		default:
			return TypeSpec{}, fmt.Errorf("%s: unknown type %q; expected string, integer, float, number, boolean, table, array, or map", context, value.str)
		}
	case luaTable:
	default:
		return TypeSpec{}, fmt.Errorf("%s must be a type name or a type table", context)
	}

	fields, order, err := tableFields(value, context)
	if err != nil {
		return TypeSpec{}, err
	}
	for _, key := range order {
		switch key {
		case "type", "optional", "fields", "items", "values", "min", "max", "name":
		default:
			return TypeSpec{}, fmt.Errorf("%s declares unknown key %q; expected type, optional, fields, items, values, min, max, or name", context, key)
		}
	}
	typeValue, ok := fields["type"]
	if !ok || typeValue.kind != luaString {
		return TypeSpec{}, fmt.Errorf("%s must declare a type string", context)
	}
	spec := TypeSpec{Type: typeValue.str}
	switch spec.Type {
	case "string", "integer", "float", "number", "boolean", "table", "array", "map":
	default:
		return TypeSpec{}, fmt.Errorf("%s: unknown type %q; expected string, integer, float, number, boolean, table, array, or map", context, spec.Type)
	}
	if optional, ok := fields["optional"]; ok {
		if optional.kind != luaBool {
			return TypeSpec{}, fmt.Errorf("%s optional must be a boolean", context)
		}
		spec.Optional = optional.boolean
	}
	for _, bound := range []struct {
		key    string
		target **float64
	}{{"min", &spec.Min}, {"max", &spec.Max}} {
		value, ok := fields[bound.key]
		if !ok {
			continue
		}
		if spec.Type != "integer" && spec.Type != "float" && spec.Type != "number" {
			return TypeSpec{}, fmt.Errorf("%s: min and max apply to numeric types only", context)
		}
		if value.kind != luaNumber {
			return TypeSpec{}, fmt.Errorf("%s %s must be a number", context, bound.key)
		}
		if spec.Type == "integer" &&
			(value.number != math.Trunc(value.number) || math.Abs(value.number) > 1<<53) {
			return TypeSpec{}, fmt.Errorf(
				"%s: integer bounds must be whole numbers within the exact integer range", context)
		}
		boundValue := value.number
		*bound.target = &boundValue
	}
	if name, ok := fields["name"]; ok {
		if spec.Type != "table" || name.kind != luaString ||
			!validDeclarationName(name.str) {
			return TypeSpec{}, fmt.Errorf("%s: name must be an identifier on a table type", context)
		}
		spec.Name = name.str
	}
	if spec.Min != nil && spec.Max != nil && *spec.Min > *spec.Max {
		return TypeSpec{}, fmt.Errorf("%s: min must not exceed max", context)
	}
	reject := func(key string) error {
		if _, present := fields[key]; present {
			return fmt.Errorf("%s: type %q must not declare %s", context, spec.Type, key)
		}
		return nil
	}
	switch spec.Type {
	case "table":
		if err := reject("items"); err != nil {
			return TypeSpec{}, err
		}
		if err := reject("values"); err != nil {
			return TypeSpec{}, err
		}
		if declared, ok := fields["fields"]; ok {
			parsed, err := parseNamedTypesAtDepth(declared, context+".fields", depth+1)
			if err != nil {
				return TypeSpec{}, err
			}
			spec.Fields = parsed
		}
	case "array":
		if err := reject("fields"); err != nil {
			return TypeSpec{}, err
		}
		if err := reject("values"); err != nil {
			return TypeSpec{}, err
		}
		items, ok := fields["items"]
		if !ok {
			return TypeSpec{}, fmt.Errorf("%s: type \"array\" must declare items", context)
		}
		parsed, err := parseTypeSpec(items, context+".items", depth+1)
		if err != nil {
			return TypeSpec{}, err
		}
		spec.Items = &parsed
	case "map":
		if err := reject("fields"); err != nil {
			return TypeSpec{}, err
		}
		if err := reject("items"); err != nil {
			return TypeSpec{}, err
		}
		values, ok := fields["values"]
		if !ok {
			return TypeSpec{}, fmt.Errorf("%s: type \"map\" must declare values", context)
		}
		parsed, err := parseTypeSpec(values, context+".values", depth+1)
		if err != nil {
			return TypeSpec{}, err
		}
		spec.Values = &parsed
	default:
		for _, key := range []string{"fields", "items", "values"} {
			if err := reject(key); err != nil {
				return TypeSpec{}, err
			}
		}
	}
	return spec, nil
}

func parseNamedTypesAtDepth(value luaValue, context string, depth int) ([]Field, error) {
	if depth > maxTypeDepth {
		return nil, fmt.Errorf("%s nests types too deeply", context)
	}
	if value.kind != luaTable {
		return nil, fmt.Errorf("%s must be a table mapping names to types", context)
	}
	fields := make([]Field, 0, len(value.entries))
	for _, entry := range value.entries {
		if entry.key == nil || entry.key.kind != luaString {
			return nil, fmt.Errorf("%s keys must be names", context)
		}
		if !validDeclarationName(entry.key.str) {
			return nil, fmt.Errorf("%s key %q is not a valid name", context, entry.key.str)
		}
		spec, err := parseTypeSpec(entry.value, context+"."+entry.key.str, depth)
		if err != nil {
			return nil, err
		}
		fields = append(fields, Field{Name: entry.key.str, Type: spec})
	}
	return fields, nil
}

// tableFields indexes a table value by its string keys, preserving
// declaration order in the returned key list.
func tableFields(value luaValue, context string) (map[string]luaValue, []string, error) {
	if value.kind != luaTable {
		return nil, nil, fmt.Errorf("%s must be a table", context)
	}
	fields := map[string]luaValue{}
	order := make([]string, 0, len(value.entries))
	for _, entry := range value.entries {
		if entry.key == nil || entry.key.kind != luaString {
			return nil, nil, fmt.Errorf("%s keys must be names", context)
		}
		fields[entry.key.str] = entry.value
		order = append(order, entry.key.str)
	}
	return fields, order, nil
}

// loadDeclaredFunctions reads the functions module declared by the
// manifest, resolved next to manifest.lua. A manifest without a
// functions field still surfaces a functions.lua sitting next to it,
// so local and installed extensions show their declaration either
// way. No declaration at all returns nil without an error; a
// declared module that is missing or unparsable is an error.
func (m Manifest) loadDeclaredFunctions() ([]FunctionDecl, error) {
	if m.Path == "" {
		return nil, nil
	}
	directory := filepath.Dir(m.Path)
	module := m.Functions
	if module == "" {
		if _, err := os.Stat(filepath.Join(directory, "functions.lua")); err != nil {
			return nil, nil
		}
		module = "functions"
	}
	path := filepath.Join(directory, filepath.FromSlash(strings.ReplaceAll(module, ".", "/"))+".lua")
	content, err := os.ReadFile(path)
	if err != nil {
		if m.Functions != "" && os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest declares functions module %q but %s was not found", module, path)
		}
		return nil, err
	}
	functions, err := ParseFunctions(content)
	if err != nil {
		return nil, fmt.Errorf("invalid functions declaration in %s: %w", path, err)
	}
	return functions, nil
}

// --- Lua table literal parser ---
//
// The parser accepts only literal data: tables, strings, numbers,
// booleans, and nil, with line and long comments. It exists so the
// CLI can read a declaration without running extension code.

type luaKind int

const (
	luaNil luaKind = iota
	luaBool
	luaNumber
	luaString
	luaTable
)

type luaEntry struct {
	key   *luaValue
	value luaValue
	line  int
}

type luaValue struct {
	kind    luaKind
	boolean bool
	number  float64
	str     string
	entries []luaEntry
}

const maxLiteralDepth = 100

type luaParser struct {
	source string
	pos    int
}

func (p *luaParser) line() int {
	return strings.Count(p.source[:p.pos], "\n") + 1
}

func (p *luaParser) errorf(format string, args ...any) error {
	return fmt.Errorf("line %d: %s", p.line(), fmt.Sprintf(format, args...))
}

// parseChunk parses an optional return, one literal value, an
// optional semicolon, and requires the input to end there.
func (p *luaParser) parseChunk() (luaValue, error) {
	p.skipSpace()
	if ident, ok := p.peekIdentifier(); ok && ident == "return" {
		p.pos += len(ident)
	}
	value, err := p.parseValue(0)
	if err != nil {
		return luaValue{}, err
	}
	p.skipSpace()
	if p.pos < len(p.source) && p.source[p.pos] == ';' {
		p.pos++
		p.skipSpace()
	}
	if p.pos < len(p.source) {
		return luaValue{}, p.errorf("unexpected content after the declaration table")
	}
	return value, nil
}

func (p *luaParser) peekIdentifier() (string, bool) {
	if p.pos >= len(p.source) {
		return "", false
	}
	r, _ := utf8.DecodeRuneInString(p.source[p.pos:])
	if r != '_' && !unicode.IsLetter(r) {
		return "", false
	}
	end := p.pos
	for end < len(p.source) {
		r, size := utf8.DecodeRuneInString(p.source[end:])
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		end += size
	}
	return p.source[p.pos:end], true
}

func (p *luaParser) skipSpace() {
	for p.pos < len(p.source) {
		switch c := p.source[p.pos]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == '\v':
			p.pos++
		case c == '-' && p.pos+1 < len(p.source) && p.source[p.pos+1] == '-':
			p.pos += 2
			if level, ok := p.longBracketLevel(); ok {
				p.skipLongBracket(level)
			} else {
				for p.pos < len(p.source) && p.source[p.pos] != '\n' {
					p.pos++
				}
			}
		default:
			return
		}
	}
}

// longBracketLevel reports the level of a long bracket opening at the
// current position, as in [[ or [==[.
func (p *luaParser) longBracketLevel() (int, bool) {
	if p.pos >= len(p.source) || p.source[p.pos] != '[' {
		return 0, false
	}
	end := p.pos + 1
	for end < len(p.source) && p.source[end] == '=' {
		end++
	}
	if end < len(p.source) && p.source[end] == '[' {
		return end - p.pos - 1, true
	}
	return 0, false
}

// skipLongBracket consumes a long bracket body up to its closing
// bracket and returns the text inside. An unterminated bracket
// consumes the rest of the input; callers that need the content
// check for the closing bracket themselves through readLongBracket.
func (p *luaParser) skipLongBracket(level int) {
	_, _ = p.readLongBracket(level)
}

func (p *luaParser) readLongBracket(level int) (string, bool) {
	opening := 2 + level
	p.pos += opening
	if p.pos < len(p.source) && p.source[p.pos] == '\n' {
		p.pos++
	} else if p.pos+1 < len(p.source) && p.source[p.pos] == '\r' && p.source[p.pos+1] == '\n' {
		p.pos += 2
	}
	closing := "]" + strings.Repeat("=", level) + "]"
	index := strings.Index(p.source[p.pos:], closing)
	if index < 0 {
		content := p.source[p.pos:]
		p.pos = len(p.source)
		return content, false
	}
	content := p.source[p.pos : p.pos+index]
	p.pos += index + len(closing)
	return content, true
}

func (p *luaParser) parseValue(depth int) (luaValue, error) {
	if depth > maxLiteralDepth {
		return luaValue{}, p.errorf("table literal nests too deeply")
	}
	p.skipSpace()
	if p.pos >= len(p.source) {
		return luaValue{}, p.errorf("unexpected end of input, expected a value")
	}
	switch c := p.source[p.pos]; {
	case c == '{':
		return p.parseTable(depth)
	case c == '"' || c == '\'' || c == '[':
		text, err := p.parseStringLiteral()
		if err != nil {
			return luaValue{}, err
		}
		return luaValue{kind: luaString, str: text}, nil
	case c == '-' || c == '.' || (c >= '0' && c <= '9'):
		return p.parseNumber()
	default:
		if ident, ok := p.peekIdentifier(); ok {
			switch ident {
			case "true":
				p.pos += len(ident)
				return luaValue{kind: luaBool, boolean: true}, nil
			case "false":
				p.pos += len(ident)
				return luaValue{kind: luaBool}, nil
			case "nil":
				p.pos += len(ident)
				return luaValue{kind: luaNil}, nil
			default:
				return luaValue{}, p.errorf("only literal values are allowed in a functions declaration, found %q", ident)
			}
		}
		return luaValue{}, p.errorf("unexpected character %q, expected a value", string(c))
	}
}

// parseStringLiteral reads one string literal, allowing Lua
// concatenation of string literals with .. so long descriptions can
// wrap across lines. Only literals concatenate; identifiers and calls
// stay rejected.
func (p *luaParser) parseStringLiteral() (string, error) {
	var text strings.Builder
	for {
		p.skipSpace()
		if p.pos >= len(p.source) {
			return "", p.errorf("unexpected end of input, expected a string")
		}
		switch c := p.source[p.pos]; {
		case c == '"' || c == '\'':
			part, err := p.parseQuotedString()
			if err != nil {
				return "", err
			}
			text.WriteString(part)
		case c == '[':
			level, ok := p.longBracketLevel()
			if !ok {
				return "", p.errorf("unexpected '[', expected a value")
			}
			part, closed := p.readLongBracket(level)
			if !closed {
				return "", p.errorf("unterminated long string")
			}
			text.WriteString(part)
		default:
			return "", p.errorf("expected a string literal after '..'")
		}
		p.skipSpace()
		if p.pos+1 < len(p.source) && p.source[p.pos:p.pos+2] == ".." {
			p.pos += 2
			continue
		}
		return text.String(), nil
	}
}

func (p *luaParser) parseTable(depth int) (luaValue, error) {
	p.pos++ // consume '{'
	table := luaValue{kind: luaTable}
	seen := map[string]bool{}
	for {
		p.skipSpace()
		if p.pos >= len(p.source) {
			return luaValue{}, p.errorf("unterminated table, expected '}'")
		}
		if p.source[p.pos] == '}' {
			p.pos++
			return table, nil
		}
		entry := luaEntry{line: p.line()}
		// name = value, when an identifier is followed by '='.
		if ident, ok := p.peekIdentifier(); ok && ident != "true" && ident != "false" && ident != "nil" {
			saved := p.pos
			p.pos += len(ident)
			p.skipSpace()
			if p.pos < len(p.source) && p.source[p.pos] == '=' &&
				(p.pos+1 >= len(p.source) || p.source[p.pos+1] != '=') {
				p.pos++
				key := luaValue{kind: luaString, str: ident}
				entry.key = &key
			} else {
				p.pos = saved
			}
		}
		if entry.key == nil && p.pos < len(p.source) && p.source[p.pos] == '[' {
			if _, isLong := p.longBracketLevel(); !isLong {
				p.pos++
				key, err := p.parseValue(depth + 1)
				if err != nil {
					return luaValue{}, err
				}
				p.skipSpace()
				if p.pos >= len(p.source) || p.source[p.pos] != ']' {
					return luaValue{}, p.errorf("expected ']' after table key")
				}
				p.pos++
				p.skipSpace()
				if p.pos >= len(p.source) || p.source[p.pos] != '=' {
					return luaValue{}, p.errorf("expected '=' after table key")
				}
				p.pos++
				entry.key = &key
			}
		}
		value, err := p.parseValue(depth + 1)
		if err != nil {
			return luaValue{}, err
		}
		entry.value = value
		if entry.key != nil {
			identity := entryKeyIdentity(*entry.key)
			if seen[identity] {
				return luaValue{}, p.errorf("duplicate key %s in table", identity)
			}
			seen[identity] = true
		}
		table.entries = append(table.entries, entry)
		p.skipSpace()
		if p.pos < len(p.source) && (p.source[p.pos] == ',' || p.source[p.pos] == ';') {
			p.pos++
			continue
		}
		if p.pos < len(p.source) && p.source[p.pos] == '}' {
			continue
		}
		return luaValue{}, p.errorf("expected ',' or '}' after table entry")
	}
}

func entryKeyIdentity(key luaValue) string {
	switch key.kind {
	case luaString:
		return strconv.Quote(key.str)
	case luaNumber:
		return strconv.FormatFloat(key.number, 'g', -1, 64)
	case luaBool:
		return strconv.FormatBool(key.boolean)
	default:
		return "nil"
	}
}

func (p *luaParser) parseQuotedString() (string, error) {
	quote := p.source[p.pos]
	p.pos++
	var builder strings.Builder
	for {
		if p.pos >= len(p.source) {
			return "", p.errorf("unterminated string")
		}
		c := p.source[p.pos]
		switch {
		case c == quote:
			p.pos++
			return builder.String(), nil
		case c == '\n' || c == '\r':
			return "", p.errorf("unterminated string")
		case c != '\\':
			builder.WriteByte(c)
			p.pos++
		default:
			p.pos++
			if p.pos >= len(p.source) {
				return "", p.errorf("unterminated string")
			}
			escaped, err := p.parseEscape()
			if err != nil {
				return "", err
			}
			builder.WriteString(escaped)
		}
	}
}

func (p *luaParser) parseEscape() (string, error) {
	c := p.source[p.pos]
	simple := map[byte]string{
		'a': "\a", 'b': "\b", 'f': "\f", 'n': "\n", 'r': "\r",
		't': "\t", 'v': "\v", '\\': "\\", '"': "\"", '\'': "'",
	}
	if text, ok := simple[c]; ok {
		p.pos++
		return text, nil
	}
	switch {
	case c == '\n':
		p.pos++
		return "\n", nil
	case c == '\r':
		p.pos++
		if p.pos < len(p.source) && p.source[p.pos] == '\n' {
			p.pos++
		}
		return "\n", nil
	case c >= '0' && c <= '9':
		end := p.pos
		for end < len(p.source) && end-p.pos < 3 && p.source[end] >= '0' && p.source[end] <= '9' {
			end++
		}
		value, err := strconv.Atoi(p.source[p.pos:end])
		if err != nil || value > 255 {
			return "", p.errorf("decimal escape must be a byte value")
		}
		p.pos = end
		return string([]byte{byte(value)}), nil
	case c == 'x':
		if p.pos+2 >= len(p.source) {
			return "", p.errorf("hexadecimal escape needs two digits")
		}
		value, err := strconv.ParseUint(p.source[p.pos+1:p.pos+3], 16, 8)
		if err != nil {
			return "", p.errorf("hexadecimal escape needs two digits")
		}
		p.pos += 3
		return string([]byte{byte(value)}), nil
	case c == 'u':
		if p.pos+1 >= len(p.source) || p.source[p.pos+1] != '{' {
			return "", p.errorf("unicode escape must look like \\u{1F600}")
		}
		end := strings.IndexByte(p.source[p.pos:], '}')
		if end < 0 {
			return "", p.errorf("unterminated unicode escape")
		}
		value, err := strconv.ParseInt(p.source[p.pos+2:p.pos+end], 16, 32)
		if err != nil || value < 0 || value > unicode.MaxRune {
			return "", p.errorf("unicode escape is not a valid code point")
		}
		p.pos += end + 1
		return string(rune(value)), nil
	default:
		return "", p.errorf("unknown escape sequence \\%c", c)
	}
}

func (p *luaParser) parseNumber() (luaValue, error) {
	start := p.pos
	if p.source[p.pos] == '-' {
		p.pos++
	}
	if p.pos+1 < len(p.source) && p.source[p.pos] == '0' &&
		(p.source[p.pos+1] == 'x' || p.source[p.pos+1] == 'X') {
		p.pos += 2
		digits := p.pos
		for p.pos < len(p.source) && isHexDigit(p.source[p.pos]) {
			p.pos++
		}
		if p.pos == digits {
			return luaValue{}, p.errorf("malformed hexadecimal number")
		}
		value, err := strconv.ParseInt(p.source[start:p.pos], 0, 64)
		if err != nil {
			return luaValue{}, p.errorf("malformed number %q", p.source[start:p.pos])
		}
		return luaValue{kind: luaNumber, number: float64(value)}, nil
	}
	digits := 0
	for p.pos < len(p.source) && p.source[p.pos] >= '0' && p.source[p.pos] <= '9' {
		p.pos++
		digits++
	}
	if p.pos < len(p.source) && p.source[p.pos] == '.' &&
		(p.pos+1 >= len(p.source) || p.source[p.pos+1] != '.') {
		p.pos++
		for p.pos < len(p.source) && p.source[p.pos] >= '0' && p.source[p.pos] <= '9' {
			p.pos++
			digits++
		}
	}
	if digits == 0 {
		return luaValue{}, p.errorf("malformed number")
	}
	if p.pos < len(p.source) && (p.source[p.pos] == 'e' || p.source[p.pos] == 'E') {
		p.pos++
		if p.pos < len(p.source) && (p.source[p.pos] == '+' || p.source[p.pos] == '-') {
			p.pos++
		}
		exponent := p.pos
		for p.pos < len(p.source) && p.source[p.pos] >= '0' && p.source[p.pos] <= '9' {
			p.pos++
		}
		if p.pos == exponent {
			return luaValue{}, p.errorf("malformed number exponent")
		}
	}
	if p.pos < len(p.source) {
		if r, _ := utf8.DecodeRuneInString(p.source[p.pos:]); r == '_' || unicode.IsLetter(r) {
			return luaValue{}, p.errorf("malformed number")
		}
	}
	value, err := strconv.ParseFloat(p.source[start:p.pos], 64)
	if err != nil {
		return luaValue{}, p.errorf("malformed number %q", p.source[start:p.pos])
	}
	return luaValue{kind: luaNumber, number: value}, nil
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
