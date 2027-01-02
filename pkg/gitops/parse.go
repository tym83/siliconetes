package gitops

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Build turns the token stream of the lexer block into documents: maps, slices and typed
// scalars (YAML 1.2 core schema). This is the firmware half of manifest ingestion: the lexer
// RTL has already found every token boundary, so the firmware only assembles the tree.
func Build(src []byte, toks []Token) ([]interface{}, error) {
	p := &builder{src: src}
	for _, t := range toks {
		if t.Type == TComment {
			continue
		}
		if t.Type == TUnsup {
			return nil, fmt.Errorf("offset %d: construct not supported by the lexer block", t.Off)
		}
		p.t = append(p.t, t)
	}
	var docs []interface{}
	for {
		for p.peek() == TDocStart || p.peek() == TNewline {
			p.i++
		}
		if p.peek() == TEOF || p.i >= len(p.t) {
			return docs, nil
		}
		v, err := p.node()
		if err != nil {
			return nil, err
		}
		for p.peek() == TDedent || p.peek() == TNewline {
			p.i++
		}
		if v != nil {
			docs = append(docs, v)
		}
	}
}

type builder struct {
	src []byte
	t   []Token
	i   int
}

func (p *builder) peek() uint8 {
	if p.i >= len(p.t) {
		return TEOF
	}
	return p.t[p.i].Type
}

func (p *builder) errf(f string, a ...interface{}) error {
	off := uint32(0)
	if p.i < len(p.t) {
		off = p.t[p.i].Off
	}
	return fmt.Errorf("offset %d: %s", off, fmt.Sprintf(f, a...))
}

// node parses a block node starting at the current token.
func (p *builder) node() (interface{}, error) {
	switch p.peek() {
	case TKey:
		return p.blockMap()
	case TSeqItem:
		return p.blockSeq()
	case TScalar:
		v := p.scalar(p.t[p.i])
		p.i++
		if p.peek() == TNewline {
			p.i++
		}
		return v, nil
	case TLBrace, TLBrack:
		v, err := p.flow()
		if p.peek() == TNewline {
			p.i++
		}
		return v, err
	}
	return nil, p.errf("unexpected token %d", p.peek())
}

func (p *builder) blockMap() (map[string]interface{}, error) {
	m := map[string]interface{}{}
	for p.peek() == TKey {
		k := p.text(p.t[p.i])
		p.i++
		var v interface{}
		var err error
		switch p.peek() {
		case TScalar:
			v = p.scalar(p.t[p.i])
			p.i++
			if p.peek() == TNewline {
				p.i++
			}
		case TLBrace, TLBrack:
			if v, err = p.flow(); err != nil {
				return nil, err
			}
			if p.peek() == TNewline {
				p.i++
			}
		case TNewline:
			p.i++
			switch p.peek() {
			case TIndent:
				p.i++
				if v, err = p.node(); err != nil {
					return nil, err
				}
				if p.peek() != TDedent {
					return nil, p.errf("expected DEDENT after the value of %q", k)
				}
				p.i++
			case TSeqItem: // a sequence at the column of its key
				if v, err = p.blockSeq(); err != nil {
					return nil, err
				}
			}
		default:
			return nil, p.errf("unexpected token %d after key %q", p.peek(), k)
		}
		m[k] = v
	}
	return m, nil
}

func (p *builder) blockSeq() ([]interface{}, error) {
	s := []interface{}{}
	for p.peek() == TSeqItem {
		p.i++
		if p.peek() != TIndent {
			return nil, p.errf("expected INDENT after a sequence item")
		}
		p.i++
		v, err := p.node()
		if err != nil {
			return nil, err
		}
		if p.peek() != TDedent {
			return nil, p.errf("expected DEDENT at the end of a sequence item")
		}
		p.i++
		s = append(s, v)
	}
	return s, nil
}

func (p *builder) flow() (interface{}, error) {
	open := p.peek()
	p.i++
	if open == TLBrace {
		m := map[string]interface{}{}
		for p.peek() != TRBrace {
			if p.peek() != TKey {
				return nil, p.errf("expected a key in a flow mapping")
			}
			k := p.text(p.t[p.i])
			p.i++
			v, err := p.flowValue()
			if err != nil {
				return nil, err
			}
			m[k] = v
			if p.peek() == TComma {
				p.i++
			}
		}
		p.i++
		return m, nil
	}
	s := []interface{}{}
	for p.peek() != TRBrack {
		v, err := p.flowValue()
		if err != nil {
			return nil, err
		}
		s = append(s, v)
		if p.peek() == TComma {
			p.i++
		}
	}
	p.i++
	return s, nil
}

func (p *builder) flowValue() (interface{}, error) {
	switch p.peek() {
	case TScalar:
		v := p.scalar(p.t[p.i])
		p.i++
		return v, nil
	case TLBrace, TLBrack:
		return p.flow()
	case TComma, TRBrace, TRBrack:
		return nil, nil
	}
	return nil, p.errf("unexpected token %d in a flow collection", p.peek())
}

func (p *builder) text(t Token) string {
	s := string(p.src[t.Off : t.Off+t.Len])
	switch t.Style {
	case 1:
		return strings.ReplaceAll(s, "''", "'")
	case 2:
		return unescape(s)
	}
	return s
}

var (
	reInt   = regexp.MustCompile(`^[-+]?[0-9]+$`)
	reOct   = regexp.MustCompile(`^0o[0-7]+$`)
	reHex   = regexp.MustCompile(`^0x[0-9a-fA-F]+$`)
	reFloat = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)
)

// scalar resolves a plain scalar by the YAML 1.2 core schema; quoted scalars are strings.
func (p *builder) scalar(t Token) interface{} {
	s := p.text(t)
	if t.Style != 0 {
		return s
	}
	switch s {
	case "", "~", "null", "Null", "NULL":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF":
		return math.Inf(1)
	case "-.inf", "-.Inf", "-.INF":
		return math.Inf(-1)
	}
	switch {
	case reInt.MatchString(s):
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			return v
		}
	case reOct.MatchString(s):
		if v, err := strconv.ParseInt(s[2:], 8, 64); err == nil {
			return v
		}
	case reHex.MatchString(s):
		if v, err := strconv.ParseInt(s[2:], 16, 64); err == nil {
			return v
		}
	case reFloat.MatchString(s):
		if v, err := strconv.ParseFloat(s, 64); err == nil {
			return v
		}
	}
	return s
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i == len(s)-1 {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '0':
			b.WriteByte(0)
		case '"', '\\', '/':
			b.WriteByte(s[i])
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
