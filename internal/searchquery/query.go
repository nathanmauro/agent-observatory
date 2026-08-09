package searchquery

import (
	"fmt"
	"strings"
	"unicode"
)

type Query struct {
	Root Node
}

type Node interface {
	node()
}

type Term struct {
	Field    string
	Value    string
	Phrase   bool
	Wildcard bool
}

func (*Term) node() {}

type Binary struct {
	Op          string
	Left, Right Node
}

func (*Binary) node() {}

type Not struct {
	Child Node
}

func (*Not) node() {}

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokWord
	tokString
	tokColon
	tokLParen
	tokRParen
	tokOp
)

type token struct {
	kind  tokenKind
	value string
}

func Parse(input string) (*Query, error) {
	tokens, err := tokenize(input)
	if err != nil {
		return nil, err
	}
	p := parser{tokens: tokens}
	root, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("unexpected token %q", p.peek().value)
	}
	if root == nil {
		return nil, fmt.Errorf("query is empty")
	}
	return &Query{Root: root}, nil
}

func tokenize(input string) ([]token, error) {
	var out []token
	for i := 0; i < len(input); {
		r := rune(input[i])
		if unicode.IsSpace(r) {
			i++
			continue
		}
		switch input[i] {
		case ':':
			out = append(out, token{kind: tokColon, value: ":"})
			i++
			continue
		case '(':
			out = append(out, token{kind: tokLParen, value: "("})
			i++
			continue
		case ')':
			out = append(out, token{kind: tokRParen, value: ")"})
			i++
			continue
		case '"':
			start := i + 1
			i++
			var b strings.Builder
			for i < len(input) && input[i] != '"' {
				if input[i] == '\\' && i+1 < len(input) {
					i++
				}
				b.WriteByte(input[i])
				i++
			}
			if i >= len(input) {
				return nil, fmt.Errorf("unterminated quote starting at %d", start-1)
			}
			i++
			out = append(out, token{kind: tokString, value: b.String()})
			continue
		}

		start := i
		for i < len(input) && isWordByte(input[i]) {
			i++
		}
		if start == i {
			out = append(out, token{kind: tokWord, value: input[i : i+1]})
			i++
			continue
		}
		value := input[start:i]
		switch strings.ToUpper(value) {
		case "AND", "OR", "NOT":
			out = append(out, token{kind: tokOp, value: strings.ToUpper(value)})
		default:
			out = append(out, token{kind: tokWord, value: value})
		}
	}
	out = append(out, token{kind: tokEOF})
	return out, nil
}

func isWordByte(b byte) bool {
	if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
		return true
	}
	switch b {
	case '_', '-', '.', '/', '@', '*':
		return true
	default:
		return false
	}
}

type parser struct {
	tokens []token
	pos    int
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) next() token {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *parser) parseOr() (Node, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOp && p.peek().value == "OR" {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &Binary{Op: "OR", Left: left, Right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Node, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for {
		if p.peek().kind == tokOp && p.peek().value == "AND" {
			p.next()
			right, err := p.parseNot()
			if err != nil {
				return nil, err
			}
			left = &Binary{Op: "AND", Left: left, Right: right}
			continue
		}
		if beginsTerm(p.peek()) {
			right, err := p.parseNot()
			if err != nil {
				return nil, err
			}
			left = &Binary{Op: "AND", Left: left, Right: right}
			continue
		}
		return left, nil
	}
}

func (p *parser) parseNot() (Node, error) {
	if p.peek().kind == tokOp && p.peek().value == "NOT" {
		p.next()
		child, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return &Not{Child: child}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (Node, error) {
	t := p.next()
	switch t.kind {
	case tokWord:
		if p.peek().kind == tokColon {
			p.next()
			value := p.next()
			if value.kind != tokWord && value.kind != tokString {
				return nil, fmt.Errorf("expected value after %s:", t.value)
			}
			return &Term{
				Field:    normalizeField(t.value),
				Value:    value.value,
				Phrase:   value.kind == tokString,
				Wildcard: strings.Contains(value.value, "*"),
			}, nil
		}
		return &Term{Value: t.value, Wildcard: strings.Contains(t.value, "*")}, nil
	case tokString:
		return &Term{Value: t.value, Phrase: true}, nil
	case tokLParen:
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, fmt.Errorf("missing closing parenthesis")
		}
		p.next()
		return inner, nil
	default:
		return nil, fmt.Errorf("expected term, got %q", t.value)
	}
}

func beginsTerm(t token) bool {
	return t.kind == tokWord || t.kind == tokString || t.kind == tokLParen ||
		(t.kind == tokOp && t.value == "NOT")
}

func normalizeField(field string) string {
	return strings.ToLower(strings.TrimSpace(field))
}
