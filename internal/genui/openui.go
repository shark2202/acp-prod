package genui

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// UICall is one static OpenUI-subset component call.
type UICall struct {
	Name     string         `json:"name"`
	Args     map[string]any `json:"args"`
	Children []UICall       `json:"children,omitempty"`
}

const (
	openUIMaxBytes = 4096
	openUIMaxDepth = 8
	openUIMaxNodes = 32
)

type uiParser struct {
	src   []rune
	pos   int
	nodes int
}

// ParseOpenUI parses the restricted OpenUI Lang subset: whitelisted static
// component calls, literal arguments and Ref("query") references resolved
// against the definition's query bindings. Unknown expressions, arbitrary
// function calls, external loads and cycles are rejected.
func ParseOpenUI(src string, kinds map[string]ComponentSpec, refs map[string]string) ([]UICall, error) {
	if len(src) > openUIMaxBytes {
		return nil, fmt.Errorf("openui content exceeds %d bytes", openUIMaxBytes)
	}
	p := &uiParser{src: []rune(src)}
	var out []UICall
	for {
		p.skipSpace()
		if p.eof() {
			break
		}
		call, err := p.parseCall(kinds, refs, 0)
		if err != nil {
			return nil, err
		}
		out = append(out, call)
		p.skipSeparator()
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("openui content has no component call")
	}
	return out, nil
}

func (p *uiParser) eof() bool { return p.pos >= len(p.src) }

func (p *uiParser) skipSpace() {
	for !p.eof() && unicode.IsSpace(p.src[p.pos]) {
		p.pos++
	}
}

func (p *uiParser) skipSeparator() {
	p.skipSpace()
	if !p.eof() && p.src[p.pos] == ';' {
		p.pos++
	}
}

func (p *uiParser) peek() rune {
	if p.eof() {
		return 0
	}
	return p.src[p.pos]
}

func (p *uiParser) ident() string {
	p.skipSpace()
	start := p.pos
	if p.eof() || !unicode.IsLetter(p.peek()) {
		return ""
	}
	for !p.eof() && (unicode.IsLetter(p.peek()) || unicode.IsDigit(p.peek()) || p.peek() == '_') {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

func (p *uiParser) parseCall(kinds map[string]ComponentSpec, refs map[string]string, depth int) (UICall, error) {
	if depth > openUIMaxDepth {
		return UICall{}, fmt.Errorf("openui nesting exceeds %d", openUIMaxDepth)
	}
	name := p.ident()
	if name == "" {
		return UICall{}, fmt.Errorf("expected component name at offset %d", p.pos)
	}
	spec, ok := kinds[name]
	if !ok {
		return UICall{}, fmt.Errorf("unknown openui component %q", name)
	}
	p.nodes++
	if p.nodes > openUIMaxNodes {
		return UICall{}, fmt.Errorf("openui node count exceeds %d", openUIMaxNodes)
	}
	p.skipSpace()
	if p.peek() != '(' {
		return UICall{}, fmt.Errorf("%s: expected '(' at offset %d", name, p.pos)
	}
	p.pos++
	args := map[string]any{}
	for {
		p.skipSpace()
		if p.eof() {
			return UICall{}, fmt.Errorf("%s: unterminated argument list", name)
		}
		if p.peek() == ')' {
			p.pos++
			break
		}
		key := p.ident()
		if key == "" {
			return UICall{}, fmt.Errorf("%s: expected argument name at offset %d", name, p.pos)
		}
		fs, ok := spec.Fields[key]
		if !ok {
			return UICall{}, fmt.Errorf("%s: unknown argument %q", name, key)
		}
		p.skipSpace()
		if p.peek() != ':' {
			return UICall{}, fmt.Errorf("%s: expected ':' after %q", name, key)
		}
		p.pos++
		val, err := p.parseValue(refs)
		if err != nil {
			return UICall{}, fmt.Errorf("%s.%s: %w", name, key, err)
		}
		if _, dup := args[key]; dup {
			return UICall{}, fmt.Errorf("%s: duplicate argument %q", name, key)
		}
		if msg := checkUIField(key, val, fs); msg != "" {
			return UICall{}, fmt.Errorf("%s.%s: %s", name, key, msg)
		}
		args[key] = val
		p.skipSpace()
		if p.peek() == ',' {
			p.pos++
			continue
		}
		if p.peek() == ')' {
			p.pos++
			break
		}
		return UICall{}, fmt.Errorf("%s: expected ',' or ')' at offset %d", name, p.pos)
	}
	for k, fs := range spec.Fields {
		if _, has := args[k]; fs.Required && !has {
			return UICall{}, fmt.Errorf("%s: missing required argument %q", name, k)
		}
	}
	call := UICall{Name: name, Args: args}
	p.skipSpace()
	if p.peek() == '{' {
		if !spec.Container {
			return UICall{}, fmt.Errorf("%s does not accept children", name)
		}
		p.pos++
		for {
			p.skipSpace()
			if p.eof() {
				return UICall{}, fmt.Errorf("%s: unterminated child block", name)
			}
			if p.peek() == '}' {
				p.pos++
				break
			}
			child, err := p.parseCall(kinds, refs, depth+1)
			if err != nil {
				return UICall{}, err
			}
			call.Children = append(call.Children, child)
			p.skipSeparator()
		}
	}
	return call, nil
}

func (p *uiParser) parseValue(refs map[string]string) (any, error) {
	p.skipSpace()
	if p.eof() {
		return nil, fmt.Errorf("unexpected end of input")
	}
	ch := p.peek()
	switch {
	case ch == '"':
		return p.parseString()
	case ch == '-' || unicode.IsDigit(ch):
		start := p.pos
		p.pos++
		for !p.eof() && (unicode.IsDigit(p.peek()) || p.peek() == '.') {
			p.pos++
		}
		lit := string(p.src[start:p.pos])
		if strings.Contains(lit, ".") {
			f, err := strconv.ParseFloat(lit, 64)
			if err != nil {
				return nil, fmt.Errorf("invalid number %q", lit)
			}
			return f, nil
		}
		n, err := strconv.ParseInt(lit, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q", lit)
		}
		return n, nil
	}
	word := p.ident()
	switch word {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "Ref":
		p.skipSpace()
		if p.peek() != '(' {
			return nil, fmt.Errorf("Ref requires a query name")
		}
		p.pos++
		name, err := p.parseString()
		if err != nil {
			return nil, fmt.Errorf("Ref: %w", err)
		}
		s, _ := name.(string)
		if _, ok := refs[s]; !ok {
			return nil, fmt.Errorf("Ref(%q) is not a declared query binding", s)
		}
		p.skipSpace()
		if p.peek() != ')' {
			return nil, fmt.Errorf("Ref: expected ')'")
		}
		p.pos++
		return map[string]any{"$ref": s}, nil
	case "":
		return nil, fmt.Errorf("unexpected character %q at offset %d", string(ch), p.pos)
	default:
		return word, nil
	}
}

func (p *uiParser) parseString() (any, error) {
	p.pos++
	var b strings.Builder
	for !p.eof() {
		ch := p.src[p.pos]
		p.pos++
		switch ch {
		case '"':
			s := b.String()
			if pat := unsafeString(s); pat != "" {
				return nil, fmt.Errorf("string contains forbidden pattern %q", pat)
			}
			return s, nil
		case '\\':
			if p.eof() {
				return nil, fmt.Errorf("unterminated escape")
			}
			esc := p.src[p.pos]
			p.pos++
			switch esc {
			case '"', '\\', '/':
				b.WriteRune(esc)
			case 'n':
				b.WriteRune('\n')
			case 't':
				b.WriteRune('\t')
			default:
				return nil, fmt.Errorf("unsupported escape \\%c", esc)
			}
		case '\n':
			return nil, fmt.Errorf("unterminated string literal")
		default:
			b.WriteRune(ch)
		}
	}
	return nil, fmt.Errorf("unterminated string literal")
}

func checkUIField(name string, val any, fs FieldSpec) string {
	if m, ok := val.(map[string]any); ok {
		if _, isRef := m["$ref"]; isRef {
			return ""
		}
	}
	switch fs.Type {
	case "string", "enum":
		s, ok := val.(string)
		if !ok {
			return name + " must be a string literal"
		}
		if fs.MaxLen > 0 && len(s) > fs.MaxLen {
			return fmt.Sprintf("%s exceeds %d bytes", name, fs.MaxLen)
		}
		if fs.Type == "enum" && len(fs.Enum) > 0 && !containsStr(fs.Enum, s) {
			return fmt.Sprintf("%s must be one of %s", name, strings.Join(fs.Enum, ", "))
		}
	case "int":
		if _, ok := val.(int64); !ok {
			return name + " must be an integer literal"
		}
	}
	return ""
}

// RenderOpenUIPlain flattens a parsed subtree to safe plain lines for hosts
// without the component kinds. No control sequences are emitted.
func RenderOpenUIPlain(calls []UICall) []string {
	var out []string
	var walk func(c UICall, indent int)
	walk = func(c UICall, indent int) {
		pad := strings.Repeat("  ", indent)
		switch c.Name {
		case "Card":
			out = append(out, pad+fmt.Sprint(c.Args["title"]))
			for _, ch := range c.Children {
				walk(ch, indent+1)
			}
		case "Text":
			out = append(out, pad+fmt.Sprint(c.Args["text"]))
		case "Badge":
			tone := "neutral"
			if t, ok := c.Args["tone"].(string); ok {
				tone = t
			}
			out = append(out, pad+"["+tone+"] "+fmt.Sprint(c.Args["text"]))
		case "Divider":
			out = append(out, pad+"---")
		default:
			out = append(out, pad+c.Name)
		}
	}
	for _, c := range calls {
		walk(c, 0)
	}
	return out
}
