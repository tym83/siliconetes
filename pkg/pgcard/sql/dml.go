package sql

import (
	"bufio"
	"os"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/engine"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// relMeta is the SQL-layer metadata kept in engine.Relation.Meta.
type relMeta struct {
	defaults map[int]Expr
}

func meta(r *engine.Relation) *relMeta {
	if m, ok := r.Meta.(*relMeta); ok {
		return m
	}
	m := &relMeta{defaults: map[int]Expr{}}
	r.Meta = m
	return m
}

func (s *Session) checkWritable() *Error {
	if s.readOnly {
		return errf(CodeReadOnly, 0, "cannot execute this statement in a read-only transaction")
	}
	return nil
}

// assignCoerce is coerce_to_target_type for INSERT and UPDATE targets.
func (b *binder) assignCoerce(n node, col heap.Column, pos int) (node, *Error) {
	src := n.typ()
	if src == col.Type {
		return n, nil
	}
	if src == heap.UnknownOID {
		return b.coerce(n, col.Type, pos, "")
	}
	if (isInt(src) && isInt(col.Type)) || col.Type == heap.TextOID || (src == heap.NumericOID && isInt(col.Type)) {
		return castNode(n, col.Type, false, pos), nil
	}
	e := errf(CodeDatatypeMismatch, pos, "column \"%s\" is of type %s but expression is of type %s",
		col.Name, typeName(col.Type), typeName(src))
	e.Hint = "You will need to rewrite or cast the expression."
	return nil, e
}

func failingRow(vals []Value) string {
	parts := make([]string, len(vals))
	for i, v := range vals {
		if v.Null {
			parts[i] = "null"
		} else {
			parts[i] = v.Text()
		}
	}
	return "Failing row contains (" + strings.Join(parts, ", ") + ")."
}

func (s *Session) checkNotNull(r *engine.Relation, vals []Value) *Error {
	for i, c := range r.Cols {
		if c.NotNull && vals[i].Null {
			e := errf(CodeNotNull, 0, "null value in column \"%s\" of relation \"%s\" violates not-null constraint", c.Name, r.Name)
			e.Detail = failingRow(vals)
			return e
		}
	}
	return nil
}

func toDatums(vals []Value) []heap.Datum {
	d := make([]heap.Datum, len(vals))
	for i, v := range vals {
		d[i] = heap.Datum{Null: v.Null, I: v.I, S: v.S}
	}
	return d
}

// returning binds RETURNING targets against the table scope.
func (s *Session) returning(r *engine.Relation, alias string, tl []Target, params *[]uint32) ([]Column, []node, *Error) {
	if tl == nil {
		return nil, nil, nil
	}
	sc := &scope{cols: relScope(r, alias)}
	b := &binder{sc: sc, params: params, sess: s}
	var cols []Column
	var nodes []node
	for _, t := range tl {
		if st, ok := t.X.(*Star); ok {
			for i, c := range sc.cols {
				if st.Table != "" && st.Table != c.Table {
					continue
				}
				cols = append(cols, Column{Name: c.Name, Type: c.Type, RelID: r.Oid, AttNo: int16(i + 1)})
				nodes = append(nodes, &nCol{idx: i, t: c.Type})
			}
			continue
		}
		n, err := b.bind(t.X)
		if err != nil {
			return nil, nil, err
		}
		name := t.Alias
		if name == "" {
			name, _ = colName(t.X)
		}
		cols = append(cols, Column{Name: name, Type: n.typ()})
		nodes = append(nodes, n)
	}
	return cols, nodes, nil
}

func evalRow(nodes []node, ev *env) ([]Value, *Error) {
	out := make([]Value, len(nodes))
	for i, n := range nodes {
		v, err := n.eval(ev)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func (s *Session) planInsert(st *InsertStmt) (*Plan, *Error) {
	r, err := s.lookupRel(st.Table, st.TableP)
	if err != nil {
		return nil, err
	}
	var params []uint32
	// target columns
	targets := make([]int, 0, len(r.Cols))
	if st.Cols == nil {
		for i := range r.Cols {
			targets = append(targets, i)
		}
	} else {
		for k, name := range st.Cols {
			idx := -1
			for i, c := range r.Cols {
				if c.Name == name {
					idx = i
				}
			}
			if idx < 0 {
				return nil, errf(CodeUndefinedColumn, st.ColPos[k], "column \"%s\" of relation \"%s\" does not exist", name, r.Name)
			}
			targets = append(targets, idx)
		}
	}
	b := &binder{sc: &scope{}, params: &params, sess: s}
	m := meta(r)
	defaultNode := func(i int) (node, *Error) {
		if d, ok := m.defaults[i]; ok {
			n, err := b.bind(d)
			if err != nil {
				return nil, err
			}
			return b.assignCoerce(n, r.Cols[i], d.pos())
		}
		return &nConst{Value{T: r.Cols[i].Type, Null: true}}, nil
	}
	var rows [][]node
	var sel *Plan
	if st.Select != nil {
		if sel, err = s.planSelectInner(st.Select, &params); err != nil {
			return nil, err
		}
		if len(sel.Cols) > len(targets) {
			return nil, errf(CodeSyntax, 0, "INSERT has more expressions than target columns")
		}
	}
	for _, row := range st.Values {
		if len(row) > len(targets) {
			pos := 0
			if x := row[len(targets)]; x != nil {
				pos = x.pos()
			}
			return nil, errf(CodeSyntax, pos, "INSERT has more expressions than target columns")
		}
		if len(row) < len(targets) && st.Cols != nil && len(row) > 0 {
			return nil, errf(CodeSyntax, st.ColPos[len(row)], "INSERT has more target columns than expressions")
		}
		full := make([]node, len(r.Cols))
		for i := range r.Cols {
			if full[i], err = defaultNode(i); err != nil {
				return nil, err
			}
		}
		for k, x := range row {
			i := targets[k]
			if x == nil {
				continue
			}
			n, err := b.bind(x)
			if err != nil {
				return nil, err
			}
			if full[i], err = b.assignCoerce(n, r.Cols[i], x.pos()); err != nil {
				return nil, err
			}
		}
		rows = append(rows, full)
	}
	rcols, rnodes, err := s.returning(r, "", st.Returning, &params)
	if err != nil {
		return nil, err
	}
	run := func(pv []Value) (*Result, *Error) {
		if err := s.checkWritable(); err != nil {
			return nil, err
		}
		ev := &env{params: pv, sess: s}
		var values [][]Value
		for _, row := range rows {
			v, err := evalRow(row, ev)
			if err != nil {
				return nil, err
			}
			values = append(values, v)
		}
		if sel != nil {
			res, err := sel.run(pv)
			if err != nil {
				return nil, err
			}
			for _, sr := range res.Rows {
				full := make([]Value, len(r.Cols))
				for i := range r.Cols {
					dn, err := defaultNode(i)
					if err != nil {
						return nil, err
					}
					if full[i], err = dn.eval(ev); err != nil {
						return nil, err
					}
				}
				for k, v := range sr {
					i := targets[k]
					cv, err := castValue(v, r.Cols[i].Type, false)
					if err != nil {
						return nil, err
					}
					full[i] = cv
				}
				values = append(values, full)
			}
		}
		res := &Result{Cols: rcols}
		xid := s.ensureXid()
		for _, v := range values {
			if err := s.checkNotNull(r, v); err != nil {
				return nil, err
			}
			if _, err := s.e.Insert(r, toDatums(v), xid, s.cid, 0); err != nil {
				return nil, insertErr(err)
			}
			s.wrote = true
			if rnodes != nil {
				ev.row = v
				out, err := evalRow(rnodes, ev)
				if err != nil {
					return nil, err
				}
				res.Rows = append(res.Rows, out)
			}
		}
		res.Tag = "INSERT 0 " + itoa(len(values))
		return res, nil
	}
	return &Plan{Cols: rcols, ParamTypes: params, run: run}, nil
}

// lockTarget is the concurrent-update protocol of heap_update/heap_delete under
// READ COMMITTED: wait for an in-progress updater, then follow the update chain
// and re-check the WHERE clause on the newest version (EvalPlanQual). It returns
// the TID to modify, or ok=false if the row is gone.
func (s *Session) lockTarget(r *engine.Relation, tid engine.TID, b *engine.Backend, recheck func(tid engine.TID) (bool, *Error)) (engine.TID, bool, *Error) {
	for {
		t := r.Tuple(tid)
		im := heap.Infomask(t)
		xmax := heap.Xmax(t)
		if im&heap.XmaxInvalid != 0 || xmax == 0 {
			return tid, true, nil
		}
		if xmax == b.Xid {
			return tid, false, nil // already modified by this transaction
		}
		if s.e.Xacts.InProgress(xmax) {
			s.e.Xacts.Wait(xmax) // releases the engine lock
			continue
		}
		if !s.e.Xacts.DidCommit(xmax) {
			heap.SetInfomask(t, im|heap.XmaxInvalid)
			return tid, true, nil
		}
		if s.inBlock && (s.blkIso == "repeatable read" || s.blkIso == "serializable") {
			return tid, false, errf(CodeSerialization, 0, "could not serialize access due to concurrent update")
		}
		blk, off := heap.Ctid(t)
		if blk == tid.Blk && off == tid.Off {
			return tid, false, nil // deleted
		}
		tid = engine.TID{Blk: blk, Off: off}
		ok, err := recheck(tid)
		if err != nil || !ok {
			return tid, false, err
		}
	}
}

func (s *Session) planModify(table, alias string, tpos int, where Expr, params *[]uint32) (*engine.Relation, *binder, func(pv []Value, bk *engine.Backend) ([][]Value, []engine.TID, *Error), node, *Error) {
	r, err := s.lookupRel(table, tpos)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	sc := &scope{cols: relScope(r, alias)}
	b := &binder{sc: sc, params: params, sess: s}
	var whereN, residualN node
	terms, rest := offload(b, r, where)
	if where != nil {
		if whereN, err = b.bindBool(where, where.pos()); err != nil {
			return nil, nil, nil, nil, err
		}
		if len(rest) > 0 {
			if residualN, err = b.bindBool(andAll(rest), where.pos()); err != nil {
				return nil, nil, nil, nil, err
			}
		}
	}
	scan := func(pv []Value, bk *engine.Backend) ([][]Value, []engine.TID, *Error) {
		return s.scanRel(r, bk, terms, whereN, residualN, pv)
	}
	return r, b, scan, whereN, nil
}

func rowOf(r *engine.Relation, tid engine.TID) []Value {
	d, _ := heap.Deform(r.Cols, r.Tuple(tid))
	row := make([]Value, len(d))
	for i, x := range d {
		row[i] = Value{T: r.Cols[i].Type, Null: x.Null, I: x.I, S: x.S}
	}
	return row
}

func (s *Session) planUpdate(st *UpdateStmt) (*Plan, *Error) {
	var params []uint32
	r, b, scan, whereN, err := s.planModify(st.Table, st.Alias, st.TableP, st.Where, &params)
	if err != nil {
		return nil, err
	}
	sets := make([]node, len(r.Cols))
	for _, sc := range st.Sets {
		idx := -1
		for i, c := range r.Cols {
			if c.Name == sc.Col {
				idx = i
			}
		}
		if idx < 0 {
			return nil, errf(CodeUndefinedColumn, sc.P, "column \"%s\" of relation \"%s\" does not exist", sc.Col, r.Name)
		}
		var n node
		if sc.X == nil {
			n = &nConst{Value{T: r.Cols[idx].Type, Null: true}}
			if d, ok := meta(r).defaults[idx]; ok {
				if n, err = b.bind(d); err != nil {
					return nil, err
				}
			}
		} else if n, err = b.bind(sc.X); err != nil {
			return nil, err
		}
		if sets[idx], err = b.assignCoerce(n, r.Cols[idx], sc.P); err != nil {
			return nil, err
		}
	}
	rcols, rnodes, err := s.returning(r, st.Alias, st.Returning, &params)
	if err != nil {
		return nil, err
	}
	run := func(pv []Value) (*Result, *Error) {
		if err := s.checkWritable(); err != nil {
			return nil, err
		}
		s.ensureXid()
		bk := s.backend()
		rows, tids, err := scan(pv, bk)
		if err != nil {
			return nil, err
		}
		ev := &env{params: pv, sess: s}
		res := &Result{Cols: rcols}
		n := 0
		for i, tid := range tids {
			row := rows[i]
			tid, ok, err := s.lockTarget(r, tid, bk, func(t engine.TID) (bool, *Error) {
				if whereN == nil {
					row = rowOf(r, t)
					return true, nil
				}
				row = rowOf(r, t)
				ev.row = row
				v, err := whereN.eval(ev)
				return err == nil && !v.Null && v.I != 0, err
			})
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			ev.row = row
			nv := append([]Value{}, row...)
			for c, sn := range sets {
				if sn == nil {
					continue
				}
				v, err := sn.eval(ev)
				if err != nil {
					return nil, err
				}
				nv[c] = v
			}
			if err := s.checkNotNull(r, nv); err != nil {
				return nil, err
			}
			newTID, ierr := s.e.Insert(r, toDatums(nv), bk.Xid, bk.Cid, heap.Updated)
			if ierr != nil {
				return nil, insertErr(ierr)
			}
			s.e.MarkDeleted(r, tid, bk, &newTID)
			s.wrote = true
			n++
			if rnodes != nil {
				ev.row = nv
				out, err := evalRow(rnodes, ev)
				if err != nil {
					return nil, err
				}
				res.Rows = append(res.Rows, out)
			}
		}
		s.combos = bk.Combos
		res.Tag = "UPDATE " + itoa(n)
		return res, nil
	}
	return &Plan{Cols: rcols, ParamTypes: params, run: run}, nil
}

func (s *Session) planDelete(st *DeleteStmt) (*Plan, *Error) {
	var params []uint32
	r, _, scan, whereN, err := s.planModify(st.Table, st.Alias, st.TableP, st.Where, &params)
	if err != nil {
		return nil, err
	}
	rcols, rnodes, err := s.returning(r, st.Alias, st.Returning, &params)
	if err != nil {
		return nil, err
	}
	run := func(pv []Value) (*Result, *Error) {
		if err := s.checkWritable(); err != nil {
			return nil, err
		}
		s.ensureXid()
		bk := s.backend()
		rows, tids, err := scan(pv, bk)
		if err != nil {
			return nil, err
		}
		ev := &env{params: pv, sess: s}
		res := &Result{Cols: rcols}
		n := 0
		for i, tid := range tids {
			row := rows[i]
			tid, ok, err := s.lockTarget(r, tid, bk, func(t engine.TID) (bool, *Error) {
				row = rowOf(r, t)
				if whereN == nil {
					return true, nil
				}
				ev.row = row
				v, err := whereN.eval(ev)
				return err == nil && !v.Null && v.I != 0, err
			})
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
			s.e.MarkDeleted(r, tid, bk, nil)
			s.wrote = true
			n++
			if rnodes != nil {
				ev.row = row
				out, err := evalRow(rnodes, ev)
				if err != nil {
					return nil, err
				}
				res.Rows = append(res.Rows, out)
			}
		}
		s.combos = bk.Combos
		res.Tag = "DELETE " + itoa(n)
		return res, nil
	}
	return &Plan{Cols: rcols, ParamTypes: params, run: run}, nil
}

// ---------------------------------------------------------------- DDL

func (s *Session) createTable(st *CreateTableStmt) (*Result, *Error) {
	if err := s.checkWritable(); err != nil {
		return nil, err
	}
	if s.db.Lookup(st.Name) != nil {
		if st.IfNotExists {
			s.notice("relation \"%s\" already exists, skipping", st.Name)
			return &Result{Tag: "CREATE TABLE"}, nil
		}
		return nil, errf(CodeDuplicateTable, 0, "relation \"%s\" already exists", st.Name)
	}
	r := &engine.Relation{Oid: s.e.NewOid(), Name: strings.ToLower(st.Name), Owner: s.user}
	m := meta(r)
	for i, c := range st.Cols {
		if c.Type.OID == 0 {
			return nil, errf(CodeUndefinedObject, c.Type.P, "type \"%s\" is not supported by the siliconetes PostgreSQL card", c.Type.Name)
		}
		for _, o := range r.Cols {
			if o.Name == c.Name {
				return nil, errf("42701", 0, "column \"%s\" specified more than once", c.Name)
			}
		}
		if strings.HasSuffix(c.Type.Name, "serial") {
			// SERIAL: NOT NULL DEFAULT nextval('<table>_<col>_seq')
			c.NotNull = true
			c.Default = &Func{Name: "nextval", Args: []Expr{&Const{V: Value{T: heap.TextOID, S: r.Name + "_" + c.Name + "_seq"}}}}
		}
		r.Cols = append(r.Cols, heap.Column{Name: c.Name, Type: c.Type.OID, NotNull: c.NotNull})
		if c.Default != nil {
			m.defaults[i] = c.Default
		}
	}
	s.db.Tables[r.Name] = r
	return &Result{Tag: "CREATE TABLE"}, nil
}

func (s *Session) dropTable(st *DropTableStmt) (*Result, *Error) {
	if err := s.checkWritable(); err != nil {
		return nil, err
	}
	for _, n := range st.Names {
		if s.db.Lookup(n) == nil {
			if st.IfExists {
				s.notice("table \"%s\" does not exist, skipping", n)
				continue
			}
			return nil, errf(CodeUndefinedTable, 0, "table \"%s\" does not exist", n)
		}
	}
	for _, n := range st.Names {
		delete(s.db.Tables, strings.ToLower(n))
	}
	return &Result{Tag: "DROP TABLE"}, nil
}

func (s *Session) truncate(st *TruncateStmt) (*Result, *Error) {
	if err := s.checkWritable(); err != nil {
		return nil, err
	}
	for _, n := range st.Names {
		r, err := s.lookupRel(n, 0)
		if err != nil {
			return nil, err
		}
		r.Pages = nil
	}
	return &Result{Tag: "TRUNCATE TABLE"}, nil
}

func insertErr(err error) *Error {
	if err == engine.ErrQuota {
		return errf("53100", 0, "%v", err)
	}
	return errf("54000", 0, "%v", err)
}

// copyFrom is COPY table FROM 'file' in text format (tab-separated, \N for NULL).
func (s *Session) copyFrom(st *CopyStmt) (*Result, *Error) {
	if err := s.checkWritable(); err != nil {
		return nil, err
	}
	r, err := s.lookupRel(st.Table, st.TableP)
	if err != nil {
		return nil, err
	}
	idx := make([]int, 0, len(r.Cols))
	if st.Cols == nil {
		for i := range r.Cols {
			idx = append(idx, i)
		}
	} else {
		for _, n := range st.Cols {
			found := -1
			for i, c := range r.Cols {
				if c.Name == n {
					found = i
				}
			}
			if found < 0 {
				return nil, errf(CodeUndefinedColumn, 0, "column \"%s\" of relation \"%s\" does not exist", n, r.Name)
			}
			idx = append(idx, found)
		}
	}
	f, ferr := os.Open(st.File)
	if ferr != nil {
		return nil, errf("58P01", 0, "could not open file \"%s\" for reading: %v", st.File, ferr)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	xid := s.ensureXid()
	n := 0
	for sc.Scan() {
		line := sc.Text()
		if line == "\\." {
			break
		}
		fields := strings.Split(line, "\t")
		if len(fields) != len(idx) {
			e := errf("22P04", 0, "missing data for column \"%s\"", r.Cols[idx[min(len(fields), len(idx)-1)]].Name)
			e.Detail = "COPY " + r.Name + ", line " + itoa(n+1)
			return nil, e
		}
		vals := make([]Value, len(r.Cols))
		for i := range vals {
			vals[i] = Value{T: r.Cols[i].Type, Null: true}
		}
		for k, fv := range fields {
			i := idx[k]
			if fv == "\\N" {
				continue
			}
			v, err := input(r.Cols[i].Type, fv)
			if err != nil {
				err.Detail = "COPY " + r.Name + ", line " + itoa(n+1) + ", column " + r.Cols[i].Name + ": \"" + fv + "\""
				return nil, err
			}
			vals[i] = v
		}
		if err := s.checkNotNull(r, vals); err != nil {
			return nil, err
		}
		if _, err := s.e.Insert(r, toDatums(vals), xid, s.cid, 0); err != nil {
			return nil, insertErr(err)
		}
		n++
	}
	s.wrote = true
	return &Result{Tag: "COPY " + itoa(n)}, nil
}

// planCreateAs is CREATE TABLE name AS SELECT.
func (s *Session) planCreateAs(st *CreateTableAsStmt) (*Plan, *Error) {
	var params []uint32
	sel, err := s.planSelectInner(st.Select, &params)
	if err != nil {
		return nil, err
	}
	run := func(pv []Value) (*Result, *Error) {
		if err := s.checkWritable(); err != nil {
			return nil, err
		}
		if s.db.Lookup(st.Name) != nil {
			return nil, errf(CodeDuplicateTable, 0, "relation \"%s\" already exists", st.Name)
		}
		res, err := sel.run(pv)
		if err != nil {
			return nil, err
		}
		r := &engine.Relation{Oid: s.e.NewOid(), Name: strings.ToLower(st.Name), Owner: s.user}
		for _, c := range sel.Cols {
			t := c.Type
			if t == heap.UnknownOID {
				t = heap.TextOID
			}
			if t == heap.NumericOID {
				return nil, unsupported(0, "numeric columns")
			}
			r.Cols = append(r.Cols, heap.Column{Name: c.Name, Type: t})
		}
		s.db.Tables[r.Name] = r
		xid := s.ensureXid()
		for _, row := range res.Rows {
			if _, err := s.e.Insert(r, toDatums(row), xid, s.cid, 0); err != nil {
				return nil, insertErr(err)
			}
		}
		s.wrote = true
		return &Result{Tag: "SELECT " + itoa(len(res.Rows))}, nil
	}
	return &Plan{ParamTypes: params, run: run}, nil
}
