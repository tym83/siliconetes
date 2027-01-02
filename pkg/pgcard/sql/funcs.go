package sql

import (
	"encoding/hex"
	"math"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

var aggNames = map[string]bool{"count": true, "sum": true, "min": true, "max": true,
	"bool_and": true, "bool_or": true, "every": true}

// ServerVersion is reported in version() and the server_version parameter.
const ServerVersion = "19.0"

func (b *binder) bindFunc(x *Func) (node, *Error) {
	name := x.Name
	if aggNames[name] {
		return b.bindAgg(x)
	}
	if x.Star || x.Distinct {
		return nil, errf(CodeUndefinedFunction, x.P, "function %s(*) does not exist", name)
	}
	args := make([]node, len(x.Args))
	for i, a := range x.Args {
		n, err := b.bind(a)
		if err != nil {
			return nil, err
		}
		args[i] = n
	}
	// function-style casts: int4(x), text(x), bool(x)
	if tn := resolveType(name, x.P); tn.OID != 0 && len(args) == 1 {
		return b.bindCast(&Cast{X: x.Args[0], Type: tn, P: x.P})
	}
	argTypes := func() string {
		var s []string
		for _, a := range args {
			s = append(s, typeName(a.typ()))
		}
		return strings.Join(s, ", ")
	}
	noFunc := func() *Error {
		if !knownFuncs[name] {
			return unsupported(x.P, "function "+name+"()")
		}
		e := errf(CodeUndefinedFunction, x.P, "function %s(%s) does not exist", name, argTypes())
		e.Detail = "No function of that name accepts the given argument types."
		e.Hint = "You might need to add explicit type casts."
		return e
	}
	intArgs := func(n int) (uint32, *Error) {
		if len(args) != n {
			return 0, noFunc()
		}
		t := uint32(heap.Int2OID)
		for i, a := range args {
			at := a.typ()
			if at == heap.UnknownOID {
				var err *Error
				if args[i], err = b.coerce(a, heap.Int4OID, x.Args[i].pos(), ""); err != nil {
					return 0, err
				}
				at = heap.Int4OID
			}
			if !isInt(at) {
				return 0, noFunc()
			}
			if widen(t, at) {
				t = at
			}
		}
		if t == heap.Int2OID && name != "abs" {
			t = heap.Int4OID
		}
		for i := range args {
			if args[i].typ() != t {
				args[i] = castNode(args[i], t, false, x.P)
			}
		}
		return t, nil
	}
	textArgs := func(n int) *Error {
		if len(args) != n {
			return noFunc()
		}
		for i, a := range args {
			switch a.typ() {
			case heap.TextOID:
			case heap.UnknownOID:
				var err *Error
				if args[i], err = b.coerce(a, heap.TextOID, x.Args[i].pos(), ""); err != nil {
					return err
				}
			default:
				return noFunc()
			}
		}
		return nil
	}
	sess := b.sess
	switch name {
	case "booleq", "boolne", "int4eq", "int4ne", "int8eq", "int8ne", "texteq", "textne":
		op := "="
		if strings.HasSuffix(name, "ne") {
			op = "<>"
		}
		if len(x.Args) != 2 {
			return nil, noFunc()
		}
		return b.bindBinary(&Binary{Op: op, L: x.Args[0], R: x.Args[1], P: x.P})
	case "concat", "concat_ws":
		if len(args) == 0 || (name == "concat_ws" && len(args) < 2) {
			return nil, noFunc()
		}
		for i := range args {
			if args[i].typ() == heap.UnknownOID {
				args[i], _ = b.coerce(args[i], heap.TextOID, x.Args[i].pos(), "")
			} else if args[i].typ() != heap.TextOID {
				args[i] = castNode(args[i], heap.TextOID, true, 0)
			}
		}
		ws := name == "concat_ws"
		return &nFunc{t: heap.TextOID, args: args, lazy: true, fn: func(v []Value) (Value, *Error) {
			if ws {
				if v[0].Null {
					return Value{T: heap.TextOID, Null: true}, nil
				}
				var parts []string
				for _, a := range v[1:] {
					if !a.Null {
						parts = append(parts, a.S)
					}
				}
				return Value{T: heap.TextOID, S: strings.Join(parts, v[0].S)}, nil
			}
			var sb strings.Builder
			for _, a := range v {
				if !a.Null {
					sb.WriteString(a.S)
				}
			}
			return Value{T: heap.TextOID, S: sb.String()}, nil
		}}, nil
	case "abs":
		t, err := intArgs(1)
		if err != nil {
			return nil, err
		}
		return &nFunc{t: t, args: args, fn: func(v []Value) (Value, *Error) {
			a := v[0].I
			if a < 0 {
				if (t == heap.Int8OID && a == math.MinInt64) || !fits(t, -a) {
					return Value{}, rangeErr(t)
				}
				a = -a
			}
			return intVal(t, a), nil
		}}, nil
	case "mod":
		t, err := intArgs(2)
		if err != nil {
			return nil, err
		}
		return &nFunc{t: t, args: args, fn: func(v []Value) (Value, *Error) {
			return intArith("%", t, v[0].I, v[1].I)
		}}, nil
	case "gcd", "lcm":
		t, err := intArgs(2)
		if err != nil {
			return nil, err
		}
		lcm := name == "lcm"
		return &nFunc{t: t, args: args, fn: func(v []Value) (Value, *Error) {
			return gcdLcm(t, v[0].I, v[1].I, lcm)
		}}, nil
	case "length", "char_length", "character_length", "octet_length":
		if err := textArgs(1); err != nil {
			return nil, err
		}
		octets := name == "octet_length"
		return &nFunc{t: heap.Int4OID, args: args, fn: func(v []Value) (Value, *Error) {
			if octets {
				return intVal(heap.Int4OID, int64(len(v[0].S))), nil
			}
			return intVal(heap.Int4OID, int64(len([]rune(v[0].S)))), nil
		}}, nil
	case "upper", "lower":
		if err := textArgs(1); err != nil {
			return nil, err
		}
		up := name == "upper"
		return &nFunc{t: heap.TextOID, args: args, fn: func(v []Value) (Value, *Error) {
			if up {
				return Value{T: heap.TextOID, S: strings.ToUpper(v[0].S)}, nil
			}
			return Value{T: heap.TextOID, S: strings.ToLower(v[0].S)}, nil
		}}, nil
	case "coalesce", "greatest", "least", "nullif":
		if len(args) == 0 || (name == "nullif" && len(args) != 2) {
			return nil, noFunc()
		}
		t := commonType(args)
		for i := range args {
			var err *Error
			if args[i], err = b.coerce(args[i], t, x.Args[i].pos(), name+" types %s and %s cannot be matched"); err != nil {
				return nil, err
			}
		}
		return &nFunc{t: t, args: args, lazy: true, fn: func(v []Value) (Value, *Error) {
			switch name {
			case "coalesce":
				for _, a := range v {
					if !a.Null {
						return a, nil
					}
				}
				return Value{T: t, Null: true}, nil
			case "nullif":
				if !v[0].Null && !v[1].Null && compareValues(v[0], v[1]) == 0 {
					return Value{T: t, Null: true}, nil
				}
				return v[0], nil
			}
			var best Value
			best.Null = true
			for _, a := range v {
				if a.Null {
					continue
				}
				if best.Null || (name == "greatest" && compareValues(a, best) > 0) ||
					(name == "least" && compareValues(a, best) < 0) {
					best = a
				}
			}
			best.T = t
			return best, nil
		}}, nil
	case "version":
		return &nConst{Value{T: heap.TextOID, S: "PostgreSQL " + ServerVersion +
			" (siliconetes PostgreSQL card: Verilated scan_filter, mvcc_vis, crc32c)"}}, nil
	case "current_database", "current_catalog":
		return &nConst{Value{T: heap.TextOID, S: sess.db.Name}}, nil
	case "current_user", "session_user", "user":
		return &nConst{Value{T: heap.TextOID, S: sess.user}}, nil
	case "current_schema":
		return &nConst{Value{T: heap.TextOID, S: "public"}}, nil
	case "pg_backend_pid":
		return &nConst{Value{T: heap.Int4OID, I: int64(sess.pid)}}, nil
	case "card_page_hex":
		// the raw 8 KB heap page as the card stores it, for pageinspect
		if len(args) != 2 {
			return nil, noFunc()
		}
		var err *Error
		if args[0], err = b.coerce(args[0], heap.TextOID, x.Args[0].pos(), ""); err != nil {
			return nil, err
		}
		if args[1], err = b.coerce(args[1], heap.Int4OID, x.Args[1].pos(), ""); err != nil {
			return nil, err
		}
		return &nFunc{t: heap.TextOID, args: args, fn: func(v []Value) (Value, *Error) {
			r, err := sess.lookupRel(v[0].S, 0)
			if err != nil {
				return Value{}, err
			}
			if v[1].I < 0 || int(v[1].I) >= len(r.Pages) {
				return Value{}, errf(CodeInvalidParam, 0, "block number %d is out of range for relation \"%s\"", v[1].I, r.Name)
			}
			return Value{T: heap.TextOID, S: hex.EncodeToString(r.Pages[v[1].I])}, nil
		}}, nil
	case "nextval":
		if err := textArgs(1); err != nil {
			return nil, err
		}
		db := sess.db
		return &nFunc{t: heap.Int8OID, args: args, lazy: true, fn: func(v []Value) (Value, *Error) {
			if db.Seqs == nil {
				db.Seqs = map[string]int64{}
			}
			db.Seqs[v[0].S]++ // like PostgreSQL, not rolled back with the transaction
			return intVal(heap.Int8OID, db.Seqs[v[0].S]), nil
		}}, nil
	case "repeat":
		if len(args) != 2 {
			return nil, noFunc()
		}
		var err *Error
		if args[0], err = b.coerce(args[0], heap.TextOID, x.Args[0].pos(), ""); err != nil {
			return nil, err
		}
		if args[1], err = b.coerce(args[1], heap.Int4OID, x.Args[1].pos(), ""); err != nil {
			return nil, err
		}
		return &nFunc{t: heap.TextOID, args: args, fn: func(v []Value) (Value, *Error) {
			if v[1].I <= 0 {
				return Value{T: heap.TextOID}, nil
			}
			return Value{T: heap.TextOID, S: strings.Repeat(v[0].S, int(v[1].I))}, nil
		}}, nil
	case "txid_current", "pg_current_xact_id":
		return &nFunc{t: heap.Int8OID, lazy: true, fn: func([]Value) (Value, *Error) {
			return intVal(heap.Int8OID, int64(sess.ensureXid())), nil
		}}, nil
	case "pg_input_is_valid":
		if err := textArgs(2); err != nil {
			return nil, err
		}
		return &nFunc{t: heap.BoolOID, args: args, fn: func(v []Value) (Value, *Error) {
			tn := resolveType(strings.TrimSpace(strings.ToLower(v[1].S)), 0)
			if tn.OID == 0 {
				return Value{}, errf(CodeUndefinedObject, 0, "type \"%s\" does not exist", v[1].S)
			}
			_, err := input(tn.OID, v[0].S)
			return Value{T: heap.BoolOID, I: b2i(err == nil)}, nil
		}}, nil
	}
	return nil, noFunc()
}

func gcdLcm(t uint32, a, b int64, lcm bool) (Value, *Error) {
	g := func(a, b int64) (int64, bool) {
		// gcd on magnitudes; MinInt overflow is reported like int4gcd
		for b != 0 {
			a, b = b, a%b
		}
		if a == math.MinInt64 || (t == heap.Int4OID && a == math.MinInt32) {
			return 0, false
		}
		if a < 0 {
			a = -a
		}
		return a, true
	}
	if !lcm {
		r, ok := g(a, b)
		if !ok {
			return Value{}, rangeErr(t)
		}
		return intVal(t, r), nil
	}
	if a == 0 || b == 0 {
		return intVal(t, 0), nil
	}
	gg, ok := g(a, b)
	if !ok {
		return Value{}, rangeErr(t)
	}
	r, err := intArith("*", t, a/gg, b)
	if err != nil {
		return Value{}, err
	}
	if r.I < 0 {
		if !fits(t, -r.I) || r.I == math.MinInt64 {
			return Value{}, rangeErr(t)
		}
		r.I = -r.I
	}
	return r, nil
}

func (b *binder) bindAgg(x *Func) (node, *Error) {
	if b.aggs == nil {
		return nil, errf(CodeGrouping, x.P, "aggregate functions are not allowed in WHERE")
	}
	if b.inAgg {
		return nil, errf(CodeGrouping, x.P, "aggregate function calls cannot be nested")
	}
	spec := aggSpec{kind: x.Name, distinct: x.Distinct}
	switch {
	case x.Star:
		if x.Name != "count" {
			return nil, errf(CodeSyntax, x.P, "%s(*) is not supported", x.Name)
		}
		spec.t = heap.Int8OID
	case len(x.Args) != 1:
		return nil, errf(CodeUndefinedFunction, x.P, "function %s with %d arguments does not exist", x.Name, len(x.Args))
	default:
		b.inAgg = true
		n, err := b.bind(x.Args[0])
		b.inAgg = false
		if err != nil {
			return nil, err
		}
		at := n.typ()
		if at == heap.UnknownOID {
			if n, err = b.coerce(n, heap.TextOID, x.Args[0].pos(), ""); err != nil {
				return nil, err
			}
			at = heap.TextOID
		}
		spec.arg = n
		switch x.Name {
		case "count":
			spec.t = heap.Int8OID
		case "sum":
			switch at {
			case heap.Int2OID, heap.Int4OID:
				spec.t = heap.Int8OID
			case heap.Int8OID:
				spec.t = heap.NumericOID
			default:
				return nil, errf(CodeUndefinedFunction, x.P, "function sum(%s) does not exist", typeName(at))
			}
		case "min", "max":
			spec.t = at
		default: // bool_and, bool_or, every
			if at != heap.BoolOID {
				return nil, errf(CodeUndefinedFunction, x.P, "function %s(%s) does not exist", x.Name, typeName(at))
			}
			spec.t = heap.BoolOID
		}
	}
	*b.aggs = append(*b.aggs, spec)
	return &nAggRef{slot: len(*b.aggs) - 1, t: spec.t}, nil
}

// aggState accumulates one aggregate over a group.
type aggState struct {
	spec  aggSpec
	count int64
	sum   int64
	big   bool // sum(int8) overflowed into numeric
	sumS  string
	best  Value
	seen  map[string]bool
	any   bool
}

func (a *aggState) add(v Value) *Error {
	if a.spec.arg != nil && v.Null {
		return nil
	}
	if a.spec.distinct {
		if a.seen == nil {
			a.seen = map[string]bool{}
		}
		k := v.Text()
		if a.seen[k] {
			return nil
		}
		a.seen[k] = true
	}
	a.count++
	switch a.spec.kind {
	case "sum":
		r := a.sum + v.I
		if (v.I > 0 && r < a.sum) || (v.I < 0 && r > a.sum) {
			if a.spec.t == heap.Int8OID {
				return rangeErr(heap.Int8OID)
			}
			return unsupported(0, "sum(bigint) beyond the bigint range")
		}
		a.sum = r
	case "min", "max":
		if !a.any || (a.spec.kind == "min" && compareValues(v, a.best) < 0) ||
			(a.spec.kind == "max" && compareValues(v, a.best) > 0) {
			a.best = v
		}
	case "bool_and", "every":
		if !a.any {
			a.best = v
		} else if v.I == 0 {
			a.best = v
		}
	case "bool_or":
		if !a.any || v.I != 0 {
			a.best = v
		}
	}
	a.any = true
	return nil
}

func (a *aggState) result() Value {
	switch a.spec.kind {
	case "count":
		return intVal(heap.Int8OID, a.count)
	case "sum":
		if !a.any {
			return Value{T: a.spec.t, Null: true}
		}
		if a.spec.t == heap.NumericOID {
			return Value{T: heap.NumericOID, S: Value{T: heap.Int8OID, I: a.sum}.Text()}
		}
		return intVal(a.spec.t, a.sum)
	}
	if !a.any {
		return Value{T: a.spec.t, Null: true}
	}
	v := a.best
	v.T = a.spec.t
	return v
}

// knownFuncs are the scalar functions the card implements.
var knownFuncs = map[string]bool{"abs": true, "mod": true, "gcd": true, "lcm": true, "length": true,
	"char_length": true, "character_length": true, "octet_length": true, "upper": true, "lower": true,
	"coalesce": true, "greatest": true, "least": true, "nullif": true, "version": true,
	"current_database": true, "current_catalog": true, "current_user": true, "session_user": true, "user": true,
	"current_schema": true, "pg_backend_pid": true, "txid_current": true, "pg_current_xact_id": true,
	"pg_input_is_valid": true, "booleq": true, "boolne": true, "int4eq": true, "int4ne": true, "int8eq": true,
	"int8ne": true, "texteq": true, "textne": true, "concat": true, "concat_ws": true, "nextval": true, "card_page_hex": true, "repeat": true}
