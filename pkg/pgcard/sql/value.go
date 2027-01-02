package sql

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// Value is a typed SQL value.
type Value struct {
	T    uint32 // type OID
	Null bool
	I    int64  // int2, int4, int8, bool
	S    string // text, unknown literal, numeric literal
}

func (v Value) isIntLit() bool {
	return v.T == heap.Int4OID || v.T == heap.Int8OID
}

func isInt(t uint32) bool { return t == heap.Int2OID || t == heap.Int4OID || t == heap.Int8OID }

func typeName(t uint32) string {
	switch t {
	case heap.Int2OID:
		return "smallint"
	case heap.Int4OID:
		return "integer"
	case heap.Int8OID:
		return "bigint"
	case heap.BoolOID:
		return "boolean"
	case heap.TextOID:
		return "text"
	case heap.NumericOID:
		return "numeric"
	case heap.UnknownOID:
		return "unknown"
	}
	return "type " + strconv.Itoa(int(t))
}

func rangeErr(t uint32) *Error {
	return errf(CodeOutOfRange, 0, "%s out of range", typeName(t))
}

func fits(t uint32, x int64) bool {
	switch t {
	case heap.Int2OID:
		return x >= math.MinInt16 && x <= math.MaxInt16
	case heap.Int4OID:
		return x >= math.MinInt32 && x <= math.MaxInt32
	}
	return true
}

func intVal(t uint32, x int64) Value { return Value{T: t, I: x} }

// parseIntLiteral types an integer constant like make_const: int4 if it fits,
// else int8, else numeric.
func parseIntLiteral(s string) (Value, bool) {
	s = strings.ReplaceAll(s, "_", "")
	base := 10
	body := s
	if len(s) > 2 && s[0] == '0' {
		switch s[1] {
		case 'x', 'X':
			base, body = 16, s[2:]
		case 'o', 'O':
			base, body = 8, s[2:]
		case 'b', 'B':
			base, body = 2, s[2:]
		}
	}
	n, ok := new(big.Int).SetString(body, base)
	if !ok {
		return Value{}, false
	}
	if n.IsInt64() {
		x := n.Int64()
		if fits(heap.Int4OID, x) {
			return intVal(heap.Int4OID, x), true
		}
		return intVal(heap.Int8OID, x), true
	}
	return Value{T: heap.NumericOID, S: n.String()}, true
}

func negConst(c *Const, pos int) *Const {
	x := -c.V.I
	if c.V.T == heap.Int8OID && c.V.I == math.MinInt64 {
		return &Const{V: Value{T: heap.NumericOID, S: "9223372036854775808"}, P: pos, Lit: true}
	}
	t := uint32(heap.Int8OID)
	if fits(heap.Int4OID, x) {
		t = heap.Int4OID
	}
	return &Const{V: intVal(t, x), P: pos, Lit: true}
}

// intIn is int2in/int4in/int8in (pg_strtoint*_safe in numutils.c): optional
// whitespace and sign, decimal or 0x/0o/0b digits with single underscores.
func intIn(t uint32, s string) (Value, *Error) {
	bad := func() *Error {
		return errf(CodeInvalidText, 0, "invalid input syntax for type %s: \"%s\"", typeName(t), s)
	}
	p := strings.Trim(s, " \t\n\r\v\f")
	neg := false
	if p != "" && (p[0] == '+' || p[0] == '-') {
		neg = p[0] == '-'
		p = p[1:]
	}
	base := 10
	if len(p) >= 2 && p[0] == '0' {
		switch p[1] {
		case 'x', 'X':
			base, p = 16, p[2:]
		case 'o', 'O':
			base, p = 8, p[2:]
		case 'b', 'B':
			base, p = 2, p[2:]
		}
	}
	if p == "" {
		return Value{}, bad()
	}
	digits := make([]byte, 0, len(p))
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == '_' {
			// an underscore must be followed by a digit; decimal input
			// must also start with a digit
			if (i == 0 && base == 10) || i == len(p)-1 || p[i+1] == '_' {
				return Value{}, bad()
			}
			continue
		}
		d := -1
		switch {
		case c >= '0' && c <= '9':
			d = int(c - '0')
		case c >= 'a' && c <= 'f':
			d = int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = int(c-'A') + 10
		}
		if d < 0 || d >= base {
			return Value{}, bad()
		}
		digits = append(digits, c)
	}
	n, ok := new(big.Int).SetString(string(digits), base)
	if !ok {
		return Value{}, bad()
	}
	if neg {
		n.Neg(n)
	}
	if !n.IsInt64() || !fits(t, n.Int64()) {
		return Value{}, errf(CodeOutOfRange, 0, "value \"%s\" is out of range for type %s", s, typeName(t))
	}
	return intVal(t, n.Int64()), nil
}

// boolIn is boolin (parse_bool_with_len in bool.c).
func boolIn(s string) (Value, *Error) {
	p := strings.ToLower(strings.Trim(s, " \t\n\r\v\f"))
	ok, v := false, false
	switch {
	case p == "":
	case strings.HasPrefix("true", p):
		ok, v = true, true
	case strings.HasPrefix("false", p):
		ok = true
	case strings.HasPrefix("yes", p):
		ok, v = true, true
	case strings.HasPrefix("no", p):
		ok = true
	case p == "on":
		ok, v = true, true
	case len(p) >= 2 && strings.HasPrefix("off", p):
		ok = true
	case p == "1":
		ok, v = true, true
	case p == "0":
		ok = true
	}
	if !ok {
		return Value{}, errf(CodeInvalidText, 0, "invalid input syntax for type boolean: \"%s\"", s)
	}
	return Value{T: heap.BoolOID, I: b2i(v)}, nil
}

// input converts a literal string to type t (the type's input function).
func input(t uint32, s string) (Value, *Error) {
	switch t {
	case heap.Int2OID, heap.Int4OID, heap.Int8OID:
		return intIn(t, s)
	case heap.BoolOID:
		return boolIn(s)
	case heap.TextOID, heap.UnknownOID:
		return Value{T: t, S: s}, nil
	case heap.NumericOID:
		if _, ok := new(big.Float).SetString(strings.TrimSpace(s)); !ok {
			return Value{}, errf(CodeInvalidText, 0, "invalid input syntax for type numeric: \"%s\"", s)
		}
		return Value{T: t, S: strings.TrimSpace(s)}, nil
	}
	return Value{}, errf(CodeFeature, 0, "type %s is not supported", typeName(t))
}

// Text is the type's output function (text format on the wire).
func (v Value) Text() string {
	switch v.T {
	case heap.Int2OID, heap.Int4OID, heap.Int8OID:
		return strconv.FormatInt(v.I, 10)
	case heap.BoolOID:
		if v.I != 0 {
			return "t"
		}
		return "f"
	}
	return v.S
}

// numericRound rounds a numeric literal to an integer, half away from zero.
func numericRound(s string) (*big.Int, bool) {
	f, ok := new(big.Float).SetPrec(256).SetString(s)
	if !ok {
		return nil, false
	}
	half := big.NewFloat(0.5)
	if f.Sign() < 0 {
		f.Sub(f, half)
	} else {
		f.Add(f, half)
	}
	n, _ := f.Int(nil)
	return n, true
}

// castValue converts v to type t as an explicit cast.
func castValue(v Value, t uint32, explicit bool) (Value, *Error) {
	if v.Null {
		return Value{T: t, Null: true}, nil
	}
	if v.T == t {
		return v, nil
	}
	switch {
	case v.T == heap.UnknownOID:
		return input(t, v.S)
	case isInt(v.T) && isInt(t):
		if !fits(t, v.I) {
			return Value{}, rangeErr(t)
		}
		return intVal(t, v.I), nil
	case t == heap.TextOID:
		if v.T == heap.BoolOID {
			if v.I != 0 {
				return Value{T: t, S: "true"}, nil
			}
			return Value{T: t, S: "false"}, nil
		}
		return Value{T: t, S: v.Text()}, nil
	case v.T == heap.TextOID:
		return input(t, v.S)
	case v.T == heap.Int4OID && t == heap.BoolOID && explicit:
		return Value{T: t, I: b2i(v.I != 0)}, nil
	case v.T == heap.BoolOID && t == heap.Int4OID && explicit:
		return intVal(t, v.I), nil
	case v.T == heap.NumericOID && isInt(t):
		n, ok := numericRound(v.S)
		if !ok {
			return Value{}, errf(CodeInvalidText, 0, "invalid input syntax for type numeric: \"%s\"", v.S)
		}
		if !n.IsInt64() || !fits(t, n.Int64()) {
			return Value{}, rangeErr(t)
		}
		return intVal(t, n.Int64()), nil
	case isInt(v.T) && t == heap.NumericOID:
		return Value{T: t, S: strconv.FormatInt(v.I, 10)}, nil
	}
	return Value{}, errf(CodeCannotCoerce, 0, "cannot cast type %s to %s", typeName(v.T), typeName(t))
}

// CodeCannotCoerce is cannot_coerce.
const CodeCannotCoerce = "42846"

// compareValues orders two non-null values of comparable types.
func compareValues(a, b Value) int {
	if (isInt(a.T) || a.T == heap.BoolOID) && (isInt(b.T) || b.T == heap.BoolOID) {
		switch {
		case a.I < b.I:
			return -1
		case a.I > b.I:
			return 1
		}
		return 0
	}
	if a.T == heap.NumericOID || b.T == heap.NumericOID {
		fa, _ := new(big.Float).SetString(numText(a))
		fb, _ := new(big.Float).SetString(numText(b))
		if fa != nil && fb != nil {
			return fa.Cmp(fb)
		}
	}
	return strings.Compare(a.Text(), b.Text())
}

func numText(v Value) string {
	if isInt(v.T) {
		return strconv.FormatInt(v.I, 10)
	}
	return v.S
}
