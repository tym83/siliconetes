package sql

import (
	"math"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// scopeCol is one column visible to expressions.
type scopeCol struct {
	Table string // alias or table name
	Name  string
	Type  uint32
	RelID uint32 // table OID for RowDescription, 0 if none
	AttNo int16
}

type scope struct {
	cols []scopeCol
}

// env is what a bound node evaluates against.
type env struct {
	row    []Value
	aggs   []Value
	params []Value
	sess   *Session
}

type node interface {
	typ() uint32
	eval(e *env) (Value, *Error)
}

type aggSpec struct {
	kind     string
	arg      node // nil for count(*)
	distinct bool
	t        uint32
}

// binder resolves names and types. aggs is non-nil where aggregates are allowed.
type binder struct {
	sc       *scope
	aggs     *[]aggSpec
	groupBy  []node
	inAgg    bool
	params   *[]uint32 // inferred parameter types ($n -> OID)
	sess     *Session
	colCheck func(idx int, pos int) *Error
}

func withPos(err *Error, pos int) *Error {
	if err != nil && err.Pos == 0 {
		err.Pos = pos
	}
	return err
}

// ---------------------------------------------------------------- nodes

type nConst struct{ v Value }

func (n *nConst) typ() uint32               { return n.v.T }
func (n *nConst) eval(*env) (Value, *Error) { return n.v, nil }

type nCol struct {
	idx int
	t   uint32
}

func (n *nCol) typ() uint32 { return n.t }
func (n *nCol) eval(e *env) (Value, *Error) {
	if n.idx >= len(e.row) {
		return Value{T: n.t, Null: true}, nil
	}
	return e.row[n.idx], nil
}

type nParam struct {
	n int
	b *binder
}

func (n *nParam) typ() uint32 {
	if n.n-1 < len(*n.b.params) && (*n.b.params)[n.n-1] != 0 {
		return (*n.b.params)[n.n-1]
	}
	return heap.UnknownOID
}
func (n *nParam) eval(e *env) (Value, *Error) {
	if n.n-1 >= len(e.params) {
		return Value{}, errf(CodeUndefinedObject, 0, "there is no parameter $%d", n.n)
	}
	v := e.params[n.n-1]
	if t := n.typ(); t != heap.UnknownOID && v.T != t {
		return castValue(v, t, true)
	}
	return v, nil
}

type nAggRef struct {
	slot int
	t    uint32
}

func (n *nAggRef) typ() uint32                 { return n.t }
func (n *nAggRef) eval(e *env) (Value, *Error) { return e.aggs[n.slot], nil }

type nFunc struct {
	t    uint32
	args []node
	pos  int
	fn   func(args []Value) (Value, *Error)
	lazy bool // fn handles NULL arguments itself
}

func (n *nFunc) typ() uint32 { return n.t }
func (n *nFunc) eval(e *env) (Value, *Error) {
	vals := make([]Value, len(n.args))
	for i, a := range n.args {
		v, err := a.eval(e)
		if err != nil {
			return Value{}, err
		}
		if v.Null && !n.lazy {
			return Value{T: n.t, Null: true}, nil
		}
		vals[i] = v
	}
	v, err := n.fn(vals)
	if err != nil {
		return Value{}, withPos(err, n.pos)
	}
	return v, nil
}

type nBool struct {
	and  bool
	l, r node
}

func (n *nBool) typ() uint32 { return heap.BoolOID }
func (n *nBool) eval(e *env) (Value, *Error) {
	a, err := n.l.eval(e)
	if err != nil {
		return Value{}, err
	}
	if !a.Null && (a.I != 0) != n.and { // short circuit
		return a, nil
	}
	b, err := n.r.eval(e)
	if err != nil {
		return Value{}, err
	}
	if n.and {
		switch {
		case !b.Null && b.I == 0:
			return b, nil
		case a.Null || b.Null:
			return Value{T: heap.BoolOID, Null: true}, nil
		}
		return Value{T: heap.BoolOID, I: 1}, nil
	}
	switch {
	case !b.Null && b.I != 0:
		return b, nil
	case a.Null || b.Null:
		return Value{T: heap.BoolOID, Null: true}, nil
	}
	return Value{T: heap.BoolOID}, nil
}

type nCase struct {
	arg   node
	whens [][2]node
	els   node
	t     uint32
}

func (n *nCase) typ() uint32 { return n.t }
func (n *nCase) eval(e *env) (Value, *Error) {
	var av Value
	if n.arg != nil {
		var err *Error
		if av, err = n.arg.eval(e); err != nil {
			return Value{}, err
		}
	}
	for _, w := range n.whens {
		c, err := w[0].eval(e)
		if err != nil {
			return Value{}, err
		}
		hit := false
		if n.arg != nil {
			hit = !av.Null && !c.Null && compareValues(av, c) == 0
		} else {
			hit = !c.Null && c.I != 0
		}
		if hit {
			v, err := w[1].eval(e)
			if err != nil {
				return Value{}, err
			}
			return castValue(v, n.t, false)
		}
	}
	if n.els == nil {
		return Value{T: n.t, Null: true}, nil
	}
	v, err := n.els.eval(e)
	if err != nil {
		return Value{}, err
	}
	return castValue(v, n.t, false)
}

// ---------------------------------------------------------------- binding

func (b *binder) bind(x Expr) (node, *Error) {
	switch x := x.(type) {
	case *Const:
		return &nConst{x.V}, nil
	case *Param:
		for len(*b.params) < x.N {
			*b.params = append(*b.params, 0)
		}
		return &nParam{n: x.N, b: b}, nil
	case *ColRef:
		return b.bindCol(x)
	case *Star:
		return nil, errf(CodeSyntax, x.P, "syntax error at or near \"*\"")
	case *Unary:
		return b.bindUnary(x)
	case *Binary:
		return b.bindBinary(x)
	case *BoolOp:
		l, err := b.bindBool(x.L, x.P)
		if err != nil {
			return nil, err
		}
		r, err := b.bindBool(x.R, x.P)
		if err != nil {
			return nil, err
		}
		return &nBool{and: x.And, l: l, r: r}, nil
	case *Not:
		a, err := b.bindBool(x.X, x.P)
		if err != nil {
			return nil, err
		}
		return &nFunc{t: heap.BoolOID, args: []node{a}, fn: func(v []Value) (Value, *Error) {
			return Value{T: heap.BoolOID, I: 1 - v[0].I}, nil
		}}, nil
	case *IsNull:
		a, err := b.bind(x.X)
		if err != nil {
			return nil, err
		}
		not := x.Not
		return &nFunc{t: heap.BoolOID, args: []node{a}, lazy: true, fn: func(v []Value) (Value, *Error) {
			return Value{T: heap.BoolOID, I: b2i(v[0].Null != not)}, nil
		}}, nil
	case *IsBool:
		a, err := b.bindBool(x.X, x.P)
		if err != nil {
			return nil, err
		}
		what, not := x.What, x.Not
		return &nFunc{t: heap.BoolOID, args: []node{a}, lazy: true, fn: func(v []Value) (Value, *Error) {
			var r bool
			switch what {
			case "true":
				r = !v[0].Null && v[0].I != 0
			case "false":
				r = !v[0].Null && v[0].I == 0
			default:
				r = v[0].Null
			}
			return Value{T: heap.BoolOID, I: b2i(r != not)}, nil
		}}, nil
	case *Distinct:
		l, r, err := b.bindPair(x.L, x.R, x.P)
		if err != nil {
			return nil, err
		}
		not := x.Not
		return &nFunc{t: heap.BoolOID, args: []node{l, r}, lazy: true, fn: func(v []Value) (Value, *Error) {
			var d bool
			switch {
			case v[0].Null && v[1].Null:
				d = false
			case v[0].Null || v[1].Null:
				d = true
			default:
				d = compareValues(v[0], v[1]) != 0
			}
			return Value{T: heap.BoolOID, I: b2i(d != not)}, nil
		}}, nil
	case *Cast:
		return b.bindCast(x)
	case *Func:
		return b.bindFunc(x)
	case *Case:
		return b.bindCase(x)
	case *In:
		var e Expr
		for _, it := range x.List {
			var c Expr = &Binary{Op: "=", L: x.X, R: it, P: x.P}
			if e == nil {
				e = c
			} else {
				e = &BoolOp{And: false, L: e, R: c, P: x.P}
			}
		}
		if x.Not {
			e = &Not{X: e, P: x.P}
		}
		return b.bind(e)
	case *Between:
		var e Expr = &BoolOp{And: true, L: &Binary{Op: ">=", L: x.X, R: x.Lo, P: x.P},
			R: &Binary{Op: "<=", L: x.X, R: x.Hi, P: x.P}, P: x.P}
		if x.Not {
			e = &Not{X: e, P: x.P}
		}
		return b.bind(e)
	case *Like:
		l, err := b.bind(x.X)
		if err != nil {
			return nil, err
		}
		r, err := b.bind(x.Pat)
		if err != nil {
			return nil, err
		}
		not, il := x.Not, x.ILike
		return &nFunc{t: heap.BoolOID, args: []node{l, r}, fn: func(v []Value) (Value, *Error) {
			s, p := v[0].Text(), v[1].Text()
			if il {
				s, p = strings.ToLower(s), strings.ToLower(p)
			}
			return Value{T: heap.BoolOID, I: b2i(likeMatch(s, p) != not)}, nil
		}}, nil
	}
	return nil, unsupported(x.pos(), "this expression")
}

func (b *binder) bindCol(x *ColRef) (node, *Error) {
	found := -1
	for i, c := range b.sc.cols {
		if c.Name != x.Name || (x.Table != "" && c.Table != x.Table) {
			continue
		}
		if found >= 0 {
			return nil, errf(CodeAmbiguousColumn, x.P, "column reference \"%s\" is ambiguous", x.Name)
		}
		found = i
	}
	if found < 0 {
		if x.Table != "" {
			known := false
			for _, c := range b.sc.cols {
				if c.Table == x.Table {
					known = true
				}
			}
			if !known {
				return nil, errf(CodeUndefinedTable, x.P, "missing FROM-clause entry for table \"%s\"", x.Table)
			}
			return nil, errf(CodeUndefinedColumn, x.P, "column %s.%s does not exist", x.Table, x.Name)
		}
		return nil, errf(CodeUndefinedColumn, x.P, "column \"%s\" does not exist", x.Name)
	}
	if b.colCheck != nil && !b.inAgg {
		if err := b.colCheck(found, x.P); err != nil {
			return nil, err
		}
	}
	return &nCol{idx: found, t: b.sc.cols[found].Type}, nil
}

func (b *binder) bindBool(x Expr, pos int) (node, *Error) {
	n, err := b.bind(x)
	if err != nil {
		return nil, err
	}
	return b.coerce(n, heap.BoolOID, x.pos(), "argument of %s must be type %s, not type %s")
}

// coerce applies an implicit cast to t (unknown literals go through the input function).
func (b *binder) coerce(n node, t uint32, pos int, msg string) (node, *Error) {
	src := n.typ()
	if src == t {
		return n, nil
	}
	if p, ok := n.(*nParam); ok && src == heap.UnknownOID {
		for len(*b.params) < p.n {
			*b.params = append(*b.params, 0)
		}
		(*b.params)[p.n-1] = t
		return n, nil
	}
	if c, ok := n.(*nConst); ok && src == heap.UnknownOID {
		v, err := castValue(c.v, t, false)
		if err != nil {
			return nil, withPos(err, pos)
		}
		return &nConst{v}, nil
	}
	ok := src == heap.UnknownOID || (isInt(src) && isInt(t) && widen(src, t)) ||
		(isInt(src) && t == heap.NumericOID) || (src == heap.TextOID && t == heap.TextOID)
	if !ok {
		if msg == "" {
			return nil, errf(CodeDatatypeMismatch, pos, "cannot cast type %s to %s", typeName(src), typeName(t))
		}
		if strings.Count(msg, "%s") == 3 {
			return nil, errf(CodeDatatypeMismatch, pos, msg, "WHERE", typeName(t), typeName(src))
		}
		return nil, errf(CodeDatatypeMismatch, pos, msg, typeName(t), typeName(src))
	}
	return castNode(n, t, false, pos), nil
}

// castNode casts at run time; like PostgreSQL, run-time errors carry no position.
func castNode(n node, t uint32, explicit bool, _ int) node {
	return &nFunc{t: t, args: []node{n}, lazy: true, fn: func(v []Value) (Value, *Error) {
		return castValue(v[0], t, explicit)
	}}
}

// widen reports whether integer type a implicitly converts to b.
func widen(a, b uint32) bool {
	rank := map[uint32]int{heap.Int2OID: 1, heap.Int4OID: 2, heap.Int8OID: 3}
	return rank[a] <= rank[b]
}

func (b *binder) bindCast(x *Cast) (node, *Error) {
	if x.Type.OID == 0 {
		return nil, errf(CodeUndefinedObject, x.Type.P, "type \"%s\" is not supported by the siliconetes PostgreSQL card", x.Type.Name)
	}
	n, err := b.bind(x.X)
	if err != nil {
		return nil, err
	}
	if c, ok := n.(*nConst); ok && c.v.T == heap.UnknownOID {
		v, err := castValue(c.v, x.Type.OID, true)
		if err != nil {
			return nil, withPos(err, x.X.pos())
		}
		return &nConst{v}, nil
	}
	if p, ok := n.(*nParam); ok && p.typ() == heap.UnknownOID {
		(*b.params)[p.n-1] = x.Type.OID
		return n, nil
	}
	src := n.typ()
	allowed := src == x.Type.OID || src == heap.UnknownOID || (isInt(src) && isInt(x.Type.OID)) ||
		x.Type.OID == heap.TextOID || src == heap.TextOID ||
		(src == heap.Int4OID && x.Type.OID == heap.BoolOID) || (src == heap.BoolOID && x.Type.OID == heap.Int4OID) ||
		(src == heap.NumericOID && isInt(x.Type.OID)) || (isInt(src) && x.Type.OID == heap.NumericOID)
	if !allowed {
		return nil, errf(CodeCannotCoerce, x.P, "cannot cast type %s to %s", typeName(src), typeName(x.Type.OID))
	}
	return castNode(n, x.Type.OID, true, x.P), nil
}

// bindPair binds two operands and resolves unknown literals against the other side.
func (b *binder) bindPair(l, r Expr, pos int) (node, node, *Error) {
	ln, err := b.bind(l)
	if err != nil {
		return nil, nil, err
	}
	rn, err := b.bind(r)
	if err != nil {
		return nil, nil, err
	}
	lt, rt := ln.typ(), rn.typ()
	switch {
	case lt == heap.UnknownOID && rt != heap.UnknownOID:
		ln, err = b.coerce(ln, rt, l.pos(), "")
	case rt == heap.UnknownOID && lt != heap.UnknownOID:
		rn, err = b.coerce(rn, lt, r.pos(), "")
	case lt == heap.UnknownOID && rt == heap.UnknownOID:
		if ln, err = b.coerce(ln, heap.TextOID, l.pos(), ""); err == nil {
			rn, err = b.coerce(rn, heap.TextOID, r.pos(), "")
		}
	}
	return ln, rn, err
}

func opErr(op string, lt, rt uint32, pos int) *Error {
	e := errf(CodeUndefinedFunction, pos, "operator does not exist: %s %s %s", typeName(lt), op, typeName(rt))
	e.Detail = "No operator of that name accepts the given argument types."
	e.Hint = "You might need to add explicit type casts."
	return e
}

func (b *binder) bindBinary(x *Binary) (node, *Error) {
	if x.Op == "||" {
		ln, err := b.bind(x.L)
		if err != nil {
			return nil, err
		}
		rn, err := b.bind(x.R)
		if err != nil {
			return nil, err
		}
		lt, rt := ln.typ(), rn.typ()
		if lt != heap.TextOID && lt != heap.UnknownOID && rt != heap.TextOID && rt != heap.UnknownOID {
			return nil, opErr("||", lt, rt, x.P)
		}
		toText := func(n node, pos int) (node, *Error) {
			switch n.typ() {
			case heap.TextOID:
				return n, nil
			case heap.UnknownOID:
				return b.coerce(n, heap.TextOID, pos, "")
			}
			return castNode(n, heap.TextOID, true, pos), nil
		}
		if ln, err = toText(ln, x.L.pos()); err != nil {
			return nil, err
		}
		if rn, err = toText(rn, x.R.pos()); err != nil {
			return nil, err
		}
		return &nFunc{t: heap.TextOID, args: []node{ln, rn}, fn: func(v []Value) (Value, *Error) {
			return Value{T: heap.TextOID, S: v[0].S + v[1].S}, nil
		}}, nil
	}
	ln, rn, err := b.bindPair(x.L, x.R, x.P)
	if err != nil {
		return nil, err
	}
	lt, rt := ln.typ(), rn.typ()
	if cmpOps[x.Op] {
		comparable := (isInt(lt) && isInt(rt)) || lt == rt || (isInt(lt) && rt == heap.NumericOID) || (lt == heap.NumericOID && isInt(rt))
		if !comparable {
			return nil, opErr(x.Op, lt, rt, x.P)
		}
		op := x.Op
		return &nFunc{t: heap.BoolOID, args: []node{ln, rn}, fn: func(v []Value) (Value, *Error) {
			c := compareValues(v[0], v[1])
			var r bool
			switch op {
			case "=":
				r = c == 0
			case "<>":
				r = c != 0
			case "<":
				r = c < 0
			case "<=":
				r = c <= 0
			case ">":
				r = c > 0
			case ">=":
				r = c >= 0
			}
			return Value{T: heap.BoolOID, I: b2i(r)}, nil
		}}, nil
	}
	if !isInt(lt) || !isInt(rt) {
		return nil, opErr(x.Op, lt, rt, x.P)
	}
	t := lt
	if x.Op != "<<" && x.Op != ">>" && widen(lt, rt) {
		t = rt
	}
	if x.Op == "<<" || x.Op == ">>" {
		if rt != heap.Int4OID {
			return nil, opErr(x.Op, lt, rt, x.P)
		}
	}
	op := x.Op
	switch op {
	case "+", "-", "*", "/", "%", "<<", ">>", "&", "|", "#":
	default:
		return nil, opErr(op, lt, rt, x.P)
	}
	return &nFunc{t: t, args: []node{ln, rn}, pos: 0, fn: func(v []Value) (Value, *Error) {
		return intArith(op, t, v[0].I, v[1].I)
	}}, nil
}

// intArith implements int2/int4/int8 operators with PostgreSQL's overflow checks.
func intArith(op string, t uint32, a, b int64) (Value, *Error) {
	var r int64
	switch op {
	case "+":
		r = a + b
		if (b > 0 && r < a) || (b < 0 && r > a) || !fits(t, r) {
			return Value{}, rangeErr(t)
		}
	case "-":
		r = a - b
		if (b < 0 && r < a) || (b > 0 && r > a) || !fits(t, r) {
			return Value{}, rangeErr(t)
		}
	case "*":
		r = a * b
		if (a != 0 && (r/a != b || (a == -1 && b == math.MinInt64))) || !fits(t, r) {
			return Value{}, rangeErr(t)
		}
	case "/":
		if b == 0 {
			return Value{}, errf(CodeDivByZero, 0, "division by zero")
		}
		if b == -1 {
			if (t == heap.Int8OID && a == math.MinInt64) || !fits(t, -a) {
				return Value{}, rangeErr(t)
			}
			return intVal(t, -a), nil
		}
		r = a / b
	case "%":
		if b == 0 {
			return Value{}, errf(CodeDivByZero, 0, "division by zero")
		}
		if b == -1 {
			return intVal(t, 0), nil
		}
		r = a % b
	case "<<":
		switch t {
		case heap.Int2OID:
			r = int64(int16(int32(a) << uint32(b)))
		case heap.Int4OID:
			r = int64(int32(a) << uint32(b&31))
		default:
			r = a << uint64(b&63)
		}
	case ">>":
		switch t {
		case heap.Int4OID, heap.Int2OID:
			r = int64(int32(a) >> uint32(b&31))
		default:
			r = a >> uint64(b&63)
		}
	case "&":
		r = a & b
	case "|":
		r = a | b
	case "#":
		r = a ^ b
	}
	return intVal(t, r), nil
}

func (b *binder) bindUnary(x *Unary) (node, *Error) {
	n, err := b.bind(x.X)
	if err != nil {
		return nil, err
	}
	t := n.typ()
	if t == heap.UnknownOID {
		if n, err = b.coerce(n, heap.Int4OID, x.X.pos(), ""); err != nil {
			return nil, err
		}
		t = heap.Int4OID
	}
	if !isInt(t) {
		e := errf(CodeUndefinedFunction, x.P, "operator does not exist: %s %s", x.Op, typeName(t))
		e.Detail = "No operator of that name accepts the given argument types."
		e.Hint = "You might need to add explicit type casts."
		return nil, e
	}
	op := x.Op
	return &nFunc{t: t, args: []node{n}, fn: func(v []Value) (Value, *Error) {
		switch op {
		case "-":
			if (t == heap.Int8OID && v[0].I == math.MinInt64) || !fits(t, -v[0].I) {
				return Value{}, rangeErr(t)
			}
			return intVal(t, -v[0].I), nil
		case "@":
			a := v[0].I
			if a < 0 {
				if (t == heap.Int8OID && a == math.MinInt64) || !fits(t, -a) {
					return Value{}, rangeErr(t)
				}
				a = -a
			}
			return intVal(t, a), nil
		}
		return intVal(t, ^v[0].I), nil
	}}, nil
}

func (b *binder) bindCase(x *Case) (node, *Error) {
	c := &nCase{}
	var err *Error
	if x.Arg != nil {
		if c.arg, err = b.bind(x.Arg); err != nil {
			return nil, err
		}
	}
	var results []node
	for _, w := range x.Whens {
		var cond node
		if c.arg != nil {
			_, cond, err = b.bindPair(x.Arg, w[0], x.P)
		} else {
			cond, err = b.bindBool(w[0], x.P)
		}
		if err != nil {
			return nil, err
		}
		r, err := b.bind(w[1])
		if err != nil {
			return nil, err
		}
		c.whens = append(c.whens, [2]node{cond, r})
		results = append(results, r)
	}
	if x.Else != nil {
		if c.els, err = b.bind(x.Else); err != nil {
			return nil, err
		}
		results = append(results, c.els)
	}
	c.t = commonType(results)
	for i := range c.whens {
		if c.whens[i][1], err = b.coerce(c.whens[i][1], c.t, x.P, "CASE types %s and %s cannot be matched"); err != nil {
			return nil, err
		}
	}
	if c.els != nil {
		if c.els, err = b.coerce(c.els, c.t, x.P, "CASE types %s and %s cannot be matched"); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// commonType is select_common_type for the supported types.
func commonType(ns []node) uint32 {
	t := uint32(heap.UnknownOID)
	for _, n := range ns {
		nt := n.typ()
		switch {
		case nt == heap.UnknownOID:
		case t == heap.UnknownOID:
			t = nt
		case isInt(t) && isInt(nt) && widen(t, nt):
			t = nt
		}
	}
	if t == heap.UnknownOID {
		t = heap.TextOID
	}
	return t
}

// likeMatch implements LIKE with % and _ (backslash escapes).
func likeMatch(s, p string) bool {
	if p == "" {
		return s == ""
	}
	switch p[0] {
	case '%':
		for i := 0; i <= len(s); i++ {
			if likeMatch(s[i:], p[1:]) {
				return true
			}
		}
		return false
	case '_':
		return s != "" && likeMatch(s[1:], p[1:])
	case '\\':
		if len(p) > 1 {
			return s != "" && s[0] == p[1] && likeMatch(s[1:], p[2:])
		}
	}
	return s != "" && s[0] == p[0] && likeMatch(s[1:], p[1:])
}
