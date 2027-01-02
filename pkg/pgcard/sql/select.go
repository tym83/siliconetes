package sql

import (
	"sort"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/pgcard/engine"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// source produces the rows of one FROM item.
type source struct {
	cols []scopeCol
	rel  *engine.Relation // set for base tables
	rows func(params []Value) ([][]Value, *Error)
}

func (s *Session) lookupRel(name string, pos int) (*engine.Relation, *Error) {
	r := s.db.Lookup(name)
	if r == nil {
		return nil, errf(CodeUndefinedTable, pos, "relation \"%s\" does not exist", name)
	}
	return r, nil
}

func relScope(r *engine.Relation, alias string) []scopeCol {
	if alias == "" {
		alias = r.Name
	}
	out := make([]scopeCol, len(r.Cols))
	for i, c := range r.Cols {
		out[i] = scopeCol{Table: alias, Name: c.Name, Type: c.Type, RelID: r.Oid, AttNo: int16(i + 1)}
	}
	return out
}

func (s *Session) fromSource(f FromItem, params *[]uint32) (*source, *Error) {
	if f.Func != nil {
		return s.tableFunc(f, params)
	}
	if f.Sub != nil {
		p, err := s.planSelectInner(f.Sub, params)
		if err != nil {
			return nil, err
		}
		alias := f.Alias
		if len(f.ColAliases) > len(p.Cols) {
			return nil, errf(CodeSyntax, 0, "table \"%s\" has %d columns available but %d columns specified", alias, len(p.Cols), len(f.ColAliases))
		}
		cols := make([]scopeCol, len(p.Cols))
		for i, c := range p.Cols {
			cols[i] = scopeCol{Table: alias, Name: c.Name, Type: c.Type}
			if i < len(f.ColAliases) {
				cols[i].Name = f.ColAliases[i]
			}
		}
		return &source{cols: cols, rows: func(pv []Value) ([][]Value, *Error) {
			r, err := p.run(pv)
			if err != nil {
				return nil, err
			}
			return r.Rows, nil
		}}, nil
	}
	r, err := s.lookupRel(f.Table, f.P)
	if err != nil {
		return nil, err
	}
	return &source{cols: relScope(r, f.Alias), rel: r}, nil
}

// conjuncts splits an AND tree.
func conjuncts(x Expr) []Expr {
	if b, ok := x.(*BoolOp); ok && b.And {
		return append(conjuncts(b.L), conjuncts(b.R)...)
	}
	return []Expr{x}
}

var flipOp = map[string]string{"=": "=", "<>": "<>", "<": ">", ">": "<", "<=": ">=", ">=": "<="}
var cardOp = map[string]uint32{"=": pgcard.OpEQ, "<>": pgcard.OpNE, "<": pgcard.OpLT, "<=": pgcard.OpLE,
	">": pgcard.OpGT, ">=": pgcard.OpGE}

// offload picks the WHERE conjuncts that scan_filter can evaluate: an int4 or
// int8 column with a fixed offset (attcacheoff) compared with a non-NULL integer
// constant. The rest stays in the firmware.
func offload(b *binder, r *engine.Relation, where Expr) ([]pgcard.Term, []Expr) {
	if where == nil {
		return nil, nil
	}
	offs := heap.FixedOffsets(r.Cols)
	var terms []pgcard.Term
	var rest []Expr
	for _, c := range conjuncts(where) {
		bin, ok := c.(*Binary)
		if !ok || cardOp[bin.Op] == 0 && bin.Op != "=" || len(terms) == pgcard.NTerm {
			rest = append(rest, c)
			continue
		}
		col, cst, op := bin.L, bin.R, bin.Op
		if _, isCol := col.(*ColRef); !isCol {
			col, cst, op = bin.R, bin.L, flipOp[bin.Op]
		}
		cr, ok := col.(*ColRef)
		if !ok {
			rest = append(rest, c)
			continue
		}
		cn, err := b.bindCol(cr)
		if err != nil {
			rest = append(rest, c)
			continue
		}
		idx := cn.(*nCol).idx
		ct := r.Cols[idx].Type
		if (ct != heap.Int4OID && ct != heap.Int8OID) || offs[idx] < 0 {
			rest = append(rest, c)
			continue
		}
		vn, err := b.bind(cst)
		if err != nil {
			rest = append(rest, c)
			continue
		}
		if vn.typ() == heap.UnknownOID {
			if vn, err = b.coerce(vn, ct, cst.pos(), ""); err != nil {
				rest = append(rest, c)
				continue
			}
		}
		k, ok := vn.(*nConst)
		if !ok || k.v.Null || !isInt(k.v.T) {
			rest = append(rest, c)
			continue
		}
		terms = append(terms, pgcard.Term{Off: uint32(offs[idx]), Int8: ct == heap.Int8OID, Op: cardOp[op], Val: k.v.I})
	}
	return terms, rest
}

func andAll(xs []Expr) Expr {
	var e Expr
	for _, x := range xs {
		if e == nil {
			e = x
		} else {
			e = &BoolOp{And: true, L: e, R: x}
		}
	}
	return e
}

// scanRel runs a card scan with the offloaded terms and the residual predicate
// and returns the qualifying rows with their TIDs.
func (s *Session) scanRel(r *engine.Relation, b *engine.Backend, terms []pgcard.Term, full, residual node,
	params []Value) ([][]Value, []engine.TID, *Error) {
	var rows [][]Value
	var tids []engine.TID
	var ferr *Error
	ev := &env{params: params, sess: s}
	st, err := s.e.SeqScan(r, b, terms, func(tid engine.TID, tup []byte, offloaded bool) error {
		d, err := heap.Deform(r.Cols, tup)
		if err != nil {
			return err
		}
		row := make([]Value, len(d))
		for i, x := range d {
			row[i] = Value{T: r.Cols[i].Type, Null: x.Null, I: x.I, S: x.S}
		}
		pred := residual
		if !offloaded {
			pred = full
		}
		if pred != nil {
			ev.row = row
			v, e := pred.eval(ev)
			if e != nil {
				ferr = e
				return e
			}
			if v.Null || v.I == 0 {
				return nil
			}
		}
		rows = append(rows, row)
		tids = append(tids, tid)
		return nil
	})
	s.scanNotice(st, r.Name)
	if ferr != nil {
		return nil, nil, ferr
	}
	if err != nil {
		return nil, nil, errf("XX000", 0, "%v", err)
	}
	return rows, tids, nil
}

func (s *Session) planSelect(st *SelectStmt) (*Plan, *Error) {
	var params []uint32
	p, err := s.planSelectInner(st, &params)
	if err != nil {
		return nil, err
	}
	p.ParamTypes = params
	return p, nil
}

func colName(x Expr) (string, int) {
	switch x := x.(type) {
	case *ColRef:
		return x.Name, 2
	case *Func:
		return x.Name, 2
	case *Cast:
		if n, st := colName(x.X); st > 1 {
			return n, st
		}
		return x.Type.Name, 1
	case *Case:
		return "case", 1
	case *Const:
		if x.V.T == heap.BoolOID && !x.Lit {
			return "bool", 1
		}
	}
	return "?column?", 0
}

// planSelectInner analyzes SELECT or VALUES.
func (s *Session) planSelectInner(st *SelectStmt, params *[]uint32) (*Plan, *Error) {
	if st.Values != nil {
		return s.planValues(st, params)
	}
	var srcs []*source
	sc := &scope{}
	for _, f := range st.From {
		src, err := s.fromSource(f, params)
		if err != nil {
			return nil, err
		}
		srcs = append(srcs, src)
		sc.cols = append(sc.cols, src.cols...)
	}
	b := &binder{sc: sc, params: params, sess: s}
	// WHERE
	var whereN, residualN node
	var terms []pgcard.Term
	if st.Where != nil {
		var err *Error
		if whereN, err = b.bindBool(st.Where, st.Where.pos()); err != nil {
			return nil, err
		}
		if len(srcs) == 1 && srcs[0].rel != nil {
			var rest []Expr
			terms, rest = offload(b, srcs[0].rel, st.Where)
			if len(rest) > 0 {
				if residualN, err = b.bindBool(andAll(rest), st.Where.pos()); err != nil {
					return nil, err
				}
			}
		}
	}
	// targets
	var aggs []aggSpec
	var groupIdx []int
	var groupN []node
	for _, g := range st.GroupBy {
		if c, ok := g.(*Const); ok && c.V.T == heap.Int4OID {
			if int(c.V.I) < 1 || int(c.V.I) > len(st.Targets) {
				return nil, errf(CodeInvalidParam, c.P, "GROUP BY position %d is not in select list", c.V.I)
			}
			g = st.Targets[c.V.I-1].X
		}
		n, err := b.bind(g)
		if err != nil {
			return nil, err
		}
		groupN = append(groupN, n)
		if c, ok := n.(*nCol); ok {
			groupIdx = append(groupIdx, c.idx)
		}
	}
	tb := &binder{sc: sc, params: params, sess: s, aggs: &aggs}
	var cols []Column
	var targets []node
	for _, t := range st.Targets {
		if star, ok := t.X.(*Star); ok {
			found := false
			for i, c := range sc.cols {
				if star.Table != "" && c.Table != star.Table {
					continue
				}
				found = true
				targets = append(targets, &nCol{idx: i, t: c.Type})
				cols = append(cols, Column{Name: c.Name, Type: c.Type, RelID: c.RelID, AttNo: c.AttNo})
			}
			if !found && star.Table != "" {
				return nil, errf(CodeUndefinedTable, star.P, "missing FROM-clause entry for table \"%s\"", star.Table)
			}
			if len(st.From) == 0 {
				return nil, errf(CodeSyntax, star.P, "SELECT * with no tables specified is not valid")
			}
			continue
		}
		n, err := tb.bind(t.X)
		if err != nil {
			return nil, err
		}
		if n.typ() == heap.UnknownOID {
			n, _ = tb.coerce(n, heap.TextOID, t.X.pos(), "")
		}
		name := t.Alias
		if name == "" {
			name, _ = colName(t.X)
		}
		c := Column{Name: name, Type: n.typ()}
		if cn, ok := n.(*nCol); ok {
			c.RelID, c.AttNo = sc.cols[cn.idx].RelID, sc.cols[cn.idx].AttNo
		}
		cols = append(cols, c)
		targets = append(targets, n)
	}
	grouped := len(aggs) > 0 || len(st.GroupBy) > 0 || st.Having != nil
	var havingN node
	if grouped {
		// columns outside aggregates must be grouped (parseCheckAggregates)
		check := func(idx, pos int) *Error {
			for _, g := range groupIdx {
				if g == idx {
					return nil
				}
			}
			c := sc.cols[idx]
			return errf(CodeGrouping, pos, "column \"%s.%s\" must appear in the GROUP BY clause or be used in an aggregate function", c.Table, c.Name)
		}
		cb := &binder{sc: sc, params: params, sess: s, aggs: &[]aggSpec{}, colCheck: check}
		for _, t := range st.Targets {
			if _, ok := t.X.(*Star); ok {
				if len(sc.cols) > 0 {
					if err := check(0, t.X.pos()); err != nil {
						return nil, err
					}
				}
				continue
			}
			if _, err := cb.bind(t.X); err != nil {
				return nil, err
			}
		}
		if st.Having != nil {
			hb := &binder{sc: sc, params: params, sess: s, aggs: &aggs, colCheck: check}
			var err *Error
			if havingN, err = hb.bindBool(st.Having, st.Having.pos()); err != nil {
				return nil, err
			}
		}
	}
	// ORDER BY: output column by position or name, else an expression on the input
	type sortKey struct {
		out        int
		n          node
		desc       bool
		nullsFirst bool
	}
	var keys []sortKey
	for _, o := range st.OrderBy {
		k := sortKey{out: -1, desc: o.Desc, nullsFirst: o.Desc}
		if o.NullsSet {
			k.nullsFirst = o.NullsFirst
		}
		if c, ok := o.X.(*Const); ok && c.V.T == heap.Int4OID && c.Lit {
			if int(c.V.I) < 1 || int(c.V.I) > len(cols) {
				return nil, errf(CodeInvalidParam, c.P, "ORDER BY position %d is not in select list", c.V.I)
			}
			k.out = int(c.V.I) - 1
		} else if cr, ok := o.X.(*ColRef); ok && cr.Table == "" {
			for i, c := range cols {
				if c.Name == cr.Name && (i >= len(st.Targets) || st.Targets[i].Alias != "" || !hasCol(sc, cr.Name)) {
					k.out = i
					break
				}
			}
		}
		if k.out < 0 {
			ob := &binder{sc: sc, params: params, sess: s, aggs: &aggs}
			if grouped {
				ob.colCheck = func(idx, pos int) *Error {
					for _, g := range groupIdx {
						if g == idx {
							return nil
						}
					}
					c := sc.cols[idx]
					return errf(CodeGrouping, pos, "column \"%s.%s\" must appear in the GROUP BY clause or be used in an aggregate function", c.Table, c.Name)
				}
			}
			n, err := ob.bind(o.X)
			if err != nil {
				return nil, err
			}
			k.n = n
		}
		keys = append(keys, k)
	}
	var limitN, offsetN node
	for _, x := range []struct {
		e   Expr
		dst *node
	}{{st.Limit, &limitN}, {st.Offset, &offsetN}} {
		if x.e == nil {
			continue
		}
		n, err := b.bind(x.e)
		if err != nil {
			return nil, err
		}
		if n, err = b.coerce(n, heap.Int8OID, x.e.pos(), "argument of LIMIT must be type %s, not type %s"); err != nil {
			return nil, err
		}
		*x.dst = n
	}

	run := func(pv []Value) (*Result, *Error) {
		ev := &env{params: pv, sess: s}
		// FROM
		var input [][]Value
		if len(srcs) == 0 {
			input = [][]Value{{}}
		} else if len(srcs) == 1 && srcs[0].rel != nil {
			rows, _, err := s.scanRel(srcs[0].rel, s.backend(), terms, whereN, residualN, pv)
			if err != nil {
				return nil, err
			}
			input = rows
		} else {
			input = [][]Value{{}}
			for _, src := range srcs {
				var rows [][]Value
				if src.rel != nil {
					var err *Error
					if rows, _, err = s.scanRel(src.rel, s.backend(), nil, nil, nil, pv); err != nil {
						return nil, err
					}
				} else {
					var err *Error
					if rows, err = src.rows(pv); err != nil {
						return nil, err
					}
				}
				var next [][]Value
				for _, a := range input {
					for _, r := range rows {
						next = append(next, append(append([]Value{}, a...), r...))
					}
				}
				input = next
			}
		}
		if whereN != nil && !(len(srcs) == 1 && srcs[0].rel != nil) {
			var kept [][]Value
			for _, r := range input {
				ev.row = r
				v, err := whereN.eval(ev)
				if err != nil {
					return nil, err
				}
				if !v.Null && v.I != 0 {
					kept = append(kept, r)
				}
			}
			input = kept
		}
		type outRow struct {
			vals []Value
			keys []Value
		}
		var out []outRow
		emit := func(row []Value, aggv []Value) *Error {
			ev.row, ev.aggs = row, aggv
			o := outRow{vals: make([]Value, len(targets))}
			for i, t := range targets {
				v, err := t.eval(ev)
				if err != nil {
					return err
				}
				o.vals[i] = v
			}
			for _, k := range keys {
				if k.out >= 0 {
					o.keys = append(o.keys, o.vals[k.out])
					continue
				}
				v, err := k.n.eval(ev)
				if err != nil {
					return err
				}
				o.keys = append(o.keys, v)
			}
			out = append(out, o)
			return nil
		}
		if grouped {
			type group struct {
				first []Value
				st    []*aggState
			}
			var order []string
			groups := map[string]*group{}
			for _, r := range input {
				ev.row = r
				var kb strings.Builder
				for _, g := range groupN {
					v, err := g.eval(ev)
					if err != nil {
						return nil, err
					}
					if v.Null {
						kb.WriteString("\x00N")
					} else {
						kb.WriteString("\x00" + v.Text())
					}
				}
				k := kb.String()
				gr := groups[k]
				if gr == nil {
					gr = &group{first: r}
					for _, a := range aggs {
						gr.st = append(gr.st, &aggState{spec: a})
					}
					groups[k] = gr
					order = append(order, k)
				}
				for _, a := range gr.st {
					v := Value{}
					if a.spec.arg != nil {
						var err *Error
						if v, err = a.spec.arg.eval(ev); err != nil {
							return nil, err
						}
					}
					if err := a.add(v); err != nil {
						return nil, err
					}
				}
			}
			if len(st.GroupBy) == 0 && len(groups) == 0 {
				gr := &group{first: make([]Value, len(sc.cols))}
				for _, a := range aggs {
					gr.st = append(gr.st, &aggState{spec: a})
				}
				groups[""] = gr
				order = append(order, "")
			}
			for _, k := range order {
				gr := groups[k]
				aggv := make([]Value, len(gr.st))
				for i, a := range gr.st {
					aggv[i] = a.result()
				}
				if havingN != nil {
					ev.row, ev.aggs = gr.first, aggv
					v, err := havingN.eval(ev)
					if err != nil {
						return nil, err
					}
					if v.Null || v.I == 0 {
						continue
					}
				}
				if err := emit(gr.first, aggv); err != nil {
					return nil, err
				}
			}
		} else {
			for _, r := range input {
				if err := emit(r, nil); err != nil {
					return nil, err
				}
			}
		}
		if st.Distinct {
			seen := map[string]bool{}
			var kept []outRow
			for _, o := range out {
				var kb strings.Builder
				for _, v := range o.vals {
					if v.Null {
						kb.WriteString("\x00N")
					} else {
						kb.WriteString("\x00" + v.Text())
					}
				}
				if !seen[kb.String()] {
					seen[kb.String()] = true
					kept = append(kept, o)
				}
			}
			out = kept
			if len(keys) == 0 { // PostgreSQL sorts for DISTINCT
				sort.SliceStable(out, func(i, j int) bool {
					for c := range out[i].vals {
						if d := cmpNullsLast(out[i].vals[c], out[j].vals[c]); d != 0 {
							return d < 0
						}
					}
					return false
				})
			}
		}
		if len(keys) > 0 {
			sort.SliceStable(out, func(i, j int) bool {
				for k := range keys {
					a, b := out[i].keys[k], out[j].keys[k]
					var d int
					switch {
					case a.Null && b.Null:
					case a.Null || b.Null:
						d = 1
						if a.Null == keys[k].nullsFirst {
							d = -1
						}
					default:
						d = cmpNullsLast(a, b)
						if keys[k].desc {
							d = -d
						}
					}
					if d != 0 {
						return d < 0
					}
				}
				return false
			})
		}
		off, lim := int64(0), int64(-1)
		if offsetN != nil {
			v, err := offsetN.eval(ev)
			if err != nil {
				return nil, err
			}
			if !v.Null {
				if v.I < 0 {
					return nil, errf("2201X", 0, "OFFSET must not be negative")
				}
				off = v.I
			}
		}
		if limitN != nil {
			v, err := limitN.eval(ev)
			if err != nil {
				return nil, err
			}
			if !v.Null {
				if v.I < 0 {
					return nil, errf("2201W", 0, "LIMIT must not be negative")
				}
				lim = v.I
			}
		}
		res := &Result{Cols: cols}
		for i, o := range out {
			if int64(i) < off {
				continue
			}
			if lim >= 0 && int64(len(res.Rows)) >= lim {
				break
			}
			res.Rows = append(res.Rows, o.vals)
		}
		res.Tag = "SELECT " + itoa(len(res.Rows))
		return res, nil
	}
	return &Plan{Cols: cols, run: run}, nil
}

func hasCol(sc *scope, name string) bool {
	for _, c := range sc.cols {
		if c.Name == name {
			return true
		}
	}
	return false
}

// cmpNullsLast orders values with NULLs after everything (ASC NULLS LAST).
func cmpNullsLast(a, b Value) int {
	switch {
	case a.Null && b.Null:
		return 0
	case a.Null:
		return 1
	case b.Null:
		return -1
	}
	return compareValues(a, b)
}

func (s *Session) planValues(st *SelectStmt, params *[]uint32) (*Plan, *Error) {
	b := &binder{sc: &scope{}, params: params, sess: s}
	var rows [][]node
	n := -1
	for _, r := range st.Values {
		if n >= 0 && len(r) != n {
			return nil, errf(CodeSyntax, st.P, "VALUES lists must all be the same length")
		}
		n = len(r)
		var row []node
		for _, x := range r {
			if x == nil {
				return nil, errf(CodeSyntax, st.P, "DEFAULT is not allowed in this context")
			}
			nd, err := b.bind(x)
			if err != nil {
				return nil, err
			}
			row = append(row, nd)
		}
		rows = append(rows, row)
	}
	cols := make([]Column, n)
	for c := 0; c < n; c++ {
		var colNodes []node
		for _, r := range rows {
			colNodes = append(colNodes, r[c])
		}
		t := commonType(colNodes)
		for i := range rows {
			var err *Error
			if rows[i][c], err = b.coerce(rows[i][c], t, st.Values[i][c].pos(), "VALUES types %s and %s cannot be matched"); err != nil {
				return nil, err
			}
		}
		cols[c] = Column{Name: "column" + itoa(c+1), Type: t}
	}
	run := func(pv []Value) (*Result, *Error) {
		ev := &env{params: pv, sess: s}
		res := &Result{Cols: cols}
		for _, r := range rows {
			var out []Value
			for _, nd := range r {
				v, err := nd.eval(ev)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
			}
			res.Rows = append(res.Rows, out)
		}
		res.Tag = "SELECT " + itoa(len(res.Rows))
		return res, nil
	}
	p := &Plan{Cols: cols, run: run}
	if len(st.OrderBy) > 0 || st.Limit != nil || st.Offset != nil {
		// wrap: SELECT * FROM (VALUES ...) ORDER BY ...
		inner := *st
		inner.OrderBy, inner.Limit, inner.Offset = nil, nil, nil
		outer := &SelectStmt{Targets: []Target{{X: &Star{}}}, From: []FromItem{{Sub: &inner, Alias: "*VALUES*"}},
			OrderBy: st.OrderBy, Limit: st.Limit, Offset: st.Offset}
		return s.planSelectInner(outer, params)
	}
	return p, nil
}

func itoa(n int) string { return Value{T: heap.Int8OID, I: int64(n)}.Text() }
