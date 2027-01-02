package sql

import (
	"strconv"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// tableFunc binds a set-returning function in FROM:
//
//	generate_series(a, b [, step])       integers
//	pg_input_error_info(text, type)      like PostgreSQL 16+
//	card_heap_page(relname, blkno)       the line pointers and tuple headers of one
//	                                     heap page as the card stores them (in the
//	                                     spirit of pageinspect's heap_page_items)
func (s *Session) tableFunc(f FromItem, params *[]uint32) (*source, *Error) {
	fn := f.Func
	b := &binder{sc: &scope{}, params: params, sess: s}
	args := make([]node, len(fn.Args))
	for i, a := range fn.Args {
		n, err := b.bind(a)
		if err != nil {
			return nil, err
		}
		args[i] = n
	}
	alias := f.Alias
	mk := func(names []string, types []uint32) []scopeCol {
		cols := make([]scopeCol, len(names))
		for i := range names {
			cols[i] = scopeCol{Table: alias, Name: names[i], Type: types[i]}
			if i < len(f.ColAliases) {
				cols[i].Name = f.ColAliases[i]
			}
		}
		return cols
	}
	evalArgs := func(pv []Value) ([]Value, *Error) {
		return evalRow(args, &env{params: pv, sess: s})
	}
	coerceAll := func(t uint32) *Error {
		for i := range args {
			var err *Error
			if args[i], err = b.coerce(args[i], t, fn.Args[i].pos(), ""); err != nil {
				return err
			}
		}
		return nil
	}
	switch fn.Name {
	case "generate_series":
		if len(args) < 2 || len(args) > 3 {
			return nil, unsupported(fn.P, "this form of generate_series()")
		}
		t := commonType(args)
		if t == heap.TextOID {
			t = heap.Int4OID
		}
		if !isInt(t) {
			return nil, unsupported(fn.P, "generate_series() over "+typeName(t))
		}
		if err := coerceAll(t); err != nil {
			return nil, err
		}
		name := "generate_series"
		if len(f.ColAliases) == 0 && f.Alias != fn.Name {
			name = f.Alias
		}
		return &source{cols: mk([]string{name}, []uint32{t}), rows: func(pv []Value) ([][]Value, *Error) {
			v, err := evalArgs(pv)
			if err != nil {
				return nil, err
			}
			step := int64(1)
			if len(v) == 3 {
				step = v[2].I
			}
			if step == 0 {
				return nil, errf(CodeInvalidParam, 0, "step size cannot equal zero")
			}
			var rows [][]Value
			for x := v[0].I; (step > 0 && x <= v[1].I) || (step < 0 && x >= v[1].I); x += step {
				rows = append(rows, []Value{intVal(t, x)})
			}
			return rows, nil
		}}, nil
	case "pg_input_error_info":
		if len(args) != 2 {
			return nil, unsupported(fn.P, "this form of pg_input_error_info()")
		}
		if err := coerceAll(heap.TextOID); err != nil {
			return nil, err
		}
		cols := mk([]string{"message", "detail", "hint", "sql_error_code"},
			[]uint32{heap.TextOID, heap.TextOID, heap.TextOID, heap.TextOID})
		return &source{cols: cols, rows: func(pv []Value) ([][]Value, *Error) {
			v, err := evalArgs(pv)
			if err != nil {
				return nil, err
			}
			tn := resolveType(strings.ToLower(strings.TrimSpace(v[1].S)), 0)
			if tn.OID == 0 {
				return nil, unsupported(0, "type "+v[1].S)
			}
			null := Value{T: heap.TextOID, Null: true}
			if _, e := input(tn.OID, v[0].S); e != nil {
				return [][]Value{{tv(e.Msg), null, null, tv(e.Code)}}, nil
			}
			return [][]Value{{null, null, null, null}}, nil
		}}, nil
	case "card_heap_page":
		if len(args) != 2 {
			return nil, unsupported(fn.P, "this form of card_heap_page()")
		}
		var err *Error
		if args[0], err = b.coerce(args[0], heap.TextOID, fn.Args[0].pos(), ""); err != nil {
			return nil, err
		}
		if args[1], err = b.coerce(args[1], heap.Int4OID, fn.Args[1].pos(), ""); err != nil {
			return nil, err
		}
		names := []string{"lp", "lp_off", "lp_flags", "lp_len", "t_xmin", "t_xmax", "t_cid", "t_ctid",
			"t_infomask", "t_hoff", "hint_bits"}
		types := []uint32{heap.Int2OID, heap.Int2OID, heap.Int2OID, heap.Int2OID, heap.Int8OID, heap.Int8OID,
			heap.Int8OID, heap.TextOID, heap.Int4OID, heap.Int2OID, heap.TextOID}
		return &source{cols: mk(names, types), rows: func(pv []Value) ([][]Value, *Error) {
			v, err := evalArgs(pv)
			if err != nil {
				return nil, err
			}
			r, err := s.lookupRel(v[0].S, fn.Args[0].pos())
			if err != nil {
				return nil, err
			}
			if v[1].I < 0 || int(v[1].I) >= len(r.Pages) {
				return nil, errf(CodeInvalidParam, 0, "block number %d is out of range for relation \"%s\"", v[1].I, r.Name)
			}
			page := r.Pages[v[1].I]
			var rows [][]Value
			for off := 1; off <= heap.NumItems(page); off++ {
				lo, fl, ln := heap.ItemID(page, off)
				row := []Value{intVal(heap.Int2OID, int64(off)), intVal(heap.Int2OID, int64(lo)),
					intVal(heap.Int2OID, int64(fl)), intVal(heap.Int2OID, int64(ln))}
				if fl != heap.LPNormal {
					for i := 4; i < len(names); i++ {
						row = append(row, Value{T: types[i], Null: true})
					}
				} else {
					t := heap.Tuple(page, off)
					blk, o := heap.Ctid(t)
					row = append(row, intVal(heap.Int8OID, int64(heap.Xmin(t))), intVal(heap.Int8OID, int64(heap.Xmax(t))),
						intVal(heap.Int8OID, int64(heap.Cid(t))),
						tv("("+strconv.Itoa(int(blk))+","+strconv.Itoa(int(o))+")"),
						intVal(heap.Int4OID, int64(heap.Infomask(t))), intVal(heap.Int2OID, int64(heap.Hoff(t))),
						tv(hintNames(heap.Infomask(t))))
				}
				rows = append(rows, row)
			}
			return rows, nil
		}}, nil
	}
	return nil, unsupported(fn.P, "function "+fn.Name+"() in FROM")
}

func hintNames(im uint16) string {
	var p []string
	for _, b := range []struct {
		bit  uint16
		name string
	}{{heap.XminCommitted, "XMIN_COMMITTED"}, {heap.XminInvalid, "XMIN_INVALID"},
		{heap.XmaxCommitted, "XMAX_COMMITTED"}, {heap.XmaxInvalid, "XMAX_INVALID"},
		{heap.ComboCID, "COMBOCID"}, {heap.Updated, "UPDATED"}} {
		if im&b.bit != 0 {
			p = append(p, b.name)
		}
	}
	return strings.Join(p, "|")
}
