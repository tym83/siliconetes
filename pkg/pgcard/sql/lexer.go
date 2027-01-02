package sql

import (
	"strings"
	"unicode/utf8"
)

type tokKind int

const (
	tEOF    tokKind = iota
	tIdent          // unquoted identifier or keyword, folded to lower case
	tQIdent         // quoted identifier
	tInt            // integer literal (decimal, 0x, 0o, 0b, underscores)
	tNum            // numeric literal with a point or exponent
	tStr            // string literal
	tOp             // operator
	tParam          // $n
	tPunct          // ( ) , ; . [ ] ::
)

type token struct {
	k   tokKind
	s   string // text (folded for tIdent, unescaped for tStr)
	pos int    // byte offset in the query
}

func isOpChar(c byte) bool { return strings.IndexByte("+-*/<>=~!@#%^&|`?", c) >= 0 }

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isIdentChar(c byte) bool { return isIdentStart(c) || (c >= '0' && c <= '9') || c == '$' }

// lex splits a query into tokens following scan.l.
func lex(q string) ([]token, *Error) {
	var out []token
	i := 0
	for i < len(q) {
		c := q[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case c == '-' && i+1 < len(q) && q[i+1] == '-':
			for i < len(q) && q[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(q) && q[i+1] == '*':
			depth := 0
			for i < len(q) {
				if strings.HasPrefix(q[i:], "/*") {
					depth++
					i += 2
				} else if strings.HasPrefix(q[i:], "*/") {
					depth--
					i += 2
					if depth == 0 {
						break
					}
				} else {
					i++
				}
			}
			if depth != 0 {
				return nil, errf(CodeSyntax, charPos(q, len(q)), "unterminated /* comment")
			}
		case (c == 'E' || c == 'e') && i+1 < len(q) && q[i+1] == '\'':
			s, n, err := lexString(q, i+1, true)
			if err != nil {
				return nil, err
			}
			out = append(out, token{tStr, s, i})
			i = n
		case c == '\'':
			s, n, err := lexString(q, i, false)
			if err != nil {
				return nil, err
			}
			out = append(out, token{tStr, s, i})
			i = n
		case c == '"':
			j := i + 1
			var b strings.Builder
			for {
				if j >= len(q) {
					return nil, errf(CodeSyntax, charPos(q, i), "unterminated quoted identifier")
				}
				if q[j] == '"' {
					if j+1 < len(q) && q[j+1] == '"' {
						b.WriteByte('"')
						j += 2
						continue
					}
					break
				}
				b.WriteByte(q[j])
				j++
			}
			out = append(out, token{tQIdent, b.String(), i})
			i = j + 1
		case c >= '0' && c <= '9' || (c == '.' && i+1 < len(q) && q[i+1] >= '0' && q[i+1] <= '9'):
			t, n := lexNumber(q, i)
			out = append(out, t)
			i = n
		case isIdentStart(c):
			j := i
			for j < len(q) && isIdentChar(q[j]) {
				j++
			}
			out = append(out, token{tIdent, strings.ToLower(q[i:j]), i})
			i = j
		case c == '$' && i+1 < len(q) && q[i+1] >= '0' && q[i+1] <= '9':
			j := i + 1
			for j < len(q) && q[j] >= '0' && q[j] <= '9' {
				j++
			}
			out = append(out, token{tParam, q[i+1 : j], i})
			i = j
		case c == ':' && i+1 < len(q) && q[i+1] == ':':
			out = append(out, token{tPunct, "::", i})
			i += 2
		case strings.IndexByte("(),;.[]:", c) >= 0:
			out = append(out, token{tPunct, string(c), i})
			i++
		case isOpChar(c):
			j := i
			for j < len(q) && isOpChar(q[j]) {
				if j > i && (strings.HasPrefix(q[j:], "--") || strings.HasPrefix(q[j:], "/*")) {
					break
				}
				j++
			}
			op := q[i:j]
			// scan.l: a multi-char operator may not end in + or - unless it
			// contains one of ~ ! @ # % ^ & | ` ?
			if len(op) > 1 && !strings.ContainsAny(op, "~!@#%^&|`?") {
				for len(op) > 1 && (op[len(op)-1] == '+' || op[len(op)-1] == '-') {
					op = op[:len(op)-1]
				}
			}
			if op == "!=" {
				out = append(out, token{tOp, "<>", i})
			} else {
				out = append(out, token{tOp, op, i})
			}
			i += len(op)
		default:
			return nil, errf(CodeSyntax, charPos(q, i), "syntax error at or near \"%c\"", c)
		}
	}
	out = append(out, token{tEOF, "", len(q)})
	return out, nil
}

func lexString(q string, i int, esc bool) (string, int, *Error) {
	j := i + 1
	var b strings.Builder
	for {
		if j >= len(q) {
			return "", 0, errf(CodeSyntax, charPos(q, i), "unterminated quoted string at or near \"%s\"", q[i:])
		}
		c := q[j]
		if c == '\'' {
			if j+1 < len(q) && q[j+1] == '\'' {
				b.WriteByte('\'')
				j += 2
				continue
			}
			break
		}
		if esc && c == '\\' && j+1 < len(q) {
			j++
			switch q[j] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			default:
				b.WriteByte(q[j])
			}
			j++
			continue
		}
		b.WriteByte(c)
		j++
	}
	return b.String(), j + 1, nil
}

func lexNumber(q string, i int) (token, int) {
	j := i
	if q[i] == '0' && i+1 < len(q) && strings.IndexByte("xXoObB", q[i+1]) >= 0 {
		j = i + 2
		for j < len(q) && (isHex(q[j]) || q[j] == '_') {
			j++
		}
		return token{tInt, q[i:j], i}, j
	}
	kind := tInt
	for j < len(q) && (q[j] >= '0' && q[j] <= '9' || q[j] == '_') {
		j++
	}
	if j < len(q) && q[j] == '.' && !(j+1 < len(q) && q[j+1] == '.') {
		kind = tNum
		j++
		for j < len(q) && (q[j] >= '0' && q[j] <= '9' || q[j] == '_') {
			j++
		}
	}
	if j < len(q) && (q[j] == 'e' || q[j] == 'E') {
		k := j + 1
		if k < len(q) && (q[k] == '+' || q[k] == '-') {
			k++
		}
		if k < len(q) && q[k] >= '0' && q[k] <= '9' {
			kind = tNum
			j = k
			for j < len(q) && q[j] >= '0' && q[j] <= '9' {
				j++
			}
		}
	}
	return token{kind, q[i:j], i}, j
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// charPos converts a byte offset into PostgreSQL's 1-based character position.
func charPos(q string, off int) int {
	if off > len(q) {
		off = len(q)
	}
	return utf8.RuneCountInString(q[:off]) + 1
}
