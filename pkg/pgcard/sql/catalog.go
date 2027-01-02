package sql

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/engine"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// The card has no pg_catalog tables. psql's backslash commands \dt, \d NAME
// and \l are answered by recognizing the catalog queries psql sends and
// building the rows from the card's catalog. Other queries on pg_catalog
// relations get an empty result, so psql's optional footers print nothing.

var (
	rePattern = regexp.MustCompile(`c\.relname OPERATOR\(pg_catalog\.~\) '([^']*)'`)
	reOid     = regexp.MustCompile(`(?:c\.oid|a\.attrelid) = '(\d+)'`)
)

func textCols(names ...string) []Column {
	out := make([]Column, len(names))
	for i, n := range names {
		out[i] = Column{Name: n, Type: heap.TextOID}
	}
	return out
}

func tv(s string) Value { return Value{T: heap.TextOID, S: s} }

func formatType(t uint32) string {
	switch t {
	case heap.Int2OID:
		return "smallint"
	case heap.Int4OID:
		return "integer"
	case heap.Int8OID:
		return "bigint"
	case heap.BoolOID:
		return "boolean"
	}
	return "text"
}

func (s *Session) relByOid(oid uint32) *engine.Relation {
	for _, r := range s.db.Tables {
		if r.Oid == oid {
			return r
		}
	}
	return nil
}

func namePattern(q string) *regexp.Regexp {
	m := rePattern.FindStringSubmatch(q)
	if m == nil {
		return nil
	}
	re, err := regexp.Compile(m[1])
	if err != nil {
		return nil
	}
	return re
}

func (s *Session) catalogQuery(q string) (*Result, bool) {
	if !strings.Contains(q, "pg_catalog.") {
		return nil, false
	}
	s.e.Mu.Lock()
	defer s.e.Mu.Unlock()
	switch {
	case strings.Contains(q, "FROM pg_catalog.pg_class c") && strings.Contains(q, "c.relkind IN ('r','p'") &&
		strings.Contains(q, `as "Schema"`):
		// \dt
		re := namePattern(q)
		r := &Result{Cols: textCols("Schema", "Name", "Type", "Owner")}
		for _, rel := range s.db.SortedTables() {
			if re != nil && !re.MatchString(rel.Name) {
				continue
			}
			r.Rows = append(r.Rows, []Value{tv("public"), tv(rel.Name), tv("table"), tv(rel.Owner)})
		}
		r.Tag = "SELECT " + strconv.Itoa(len(r.Rows))
		return r, true
	case strings.Contains(q, "FROM pg_catalog.pg_database d") && strings.Contains(q, `d.datname as "Name"`):
		// \l
		r := &Result{Cols: textCols("Name", "Owner", "Encoding", "Locale Provider", "Collate", "Ctype",
			"ICU Locale", "ICU Rules", "Access privileges")}
		var names []string
		for n := range s.e.DBs {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			d := s.e.DBs[n]
			r.Rows = append(r.Rows, []Value{tv(d.Name), tv(d.Owner), tv("UTF8"), tv("libc"), tv("C"), tv("C"),
				{T: heap.TextOID, Null: true}, {T: heap.TextOID, Null: true}, {T: heap.TextOID, Null: true}})
		}
		r.Tag = "SELECT " + strconv.Itoa(len(r.Rows))
		return r, true
	case strings.HasPrefix(strings.TrimSpace(q), "SELECT c.oid,") && strings.Contains(q, "c.relname OPERATOR(pg_catalog.~)"):
		// \d NAME, step 1: find the relation
		re := namePattern(q)
		r := &Result{Cols: []Column{{Name: "oid", Type: 26}, {Name: "nspname", Type: heap.TextOID}, {Name: "relname", Type: heap.TextOID}}}
		for _, rel := range s.db.SortedTables() {
			if re == nil || re.MatchString(rel.Name) {
				r.Rows = append(r.Rows, []Value{{T: 26, S: strconv.Itoa(int(rel.Oid))}, tv("public"), tv(rel.Name)})
			}
		}
		r.Tag = "SELECT " + strconv.Itoa(len(r.Rows))
		return r, true
	case strings.Contains(q, "c.relchecks, c.relkind"):
		// \d NAME, step 2: relation properties
		r := &Result{Cols: textCols("relchecks", "relkind", "relhasindex", "relhasrules", "relhastriggers",
			"relrowsecurity", "relforcerowsecurity", "relhasoids", "relispartition", "reloptions",
			"reltablespace", "reloftype", "relpersistence", "relreplident", "amname")}
		if m := reOid.FindStringSubmatch(q); m != nil {
			oid, _ := strconv.Atoi(m[1])
			if s.relByOid(uint32(oid)) != nil {
				r.Rows = [][]Value{{tv("0"), tv("r"), tv("f"), tv("f"), tv("f"), tv("f"), tv("f"), tv("f"), tv("f"),
					tv(""), tv("0"), tv(""), tv("p"), tv("d"), tv("heap")}}
			}
		}
		r.Tag = "SELECT " + strconv.Itoa(len(r.Rows))
		return r, true
	case strings.Contains(q, "FROM pg_catalog.pg_attribute a") && strings.Contains(q, "a.attname"):
		// \d NAME, step 3: one row per column; the select list differs
		// between \d and \d+, so every item is answered by what it asks for
		items := selectItems(q)
		r := &Result{Cols: textCols(items...)}
		if m := reOid.FindStringSubmatch(q); m != nil {
			oid, _ := strconv.Atoi(m[1])
			if rel := s.relByOid(uint32(oid)); rel != nil {
				for i, c := range rel.Cols {
					row := make([]Value, len(items))
					for k, it := range items {
						row[k] = attItem(it, rel, i, c)
					}
					r.Rows = append(r.Rows, row)
				}
			}
		}
		r.Tag = "SELECT " + strconv.Itoa(len(r.Rows))
		return r, true
	}
	if strings.Contains(q, "FROM pg_catalog.") {
		return &Result{Cols: textCols("?column?"), Tag: "SELECT 0"}, true
	}
	return nil, false
}

// exprText renders a default expression for \d.
func exprText(x Expr) string {
	switch x := x.(type) {
	case *Const:
		if x.V.Null {
			return "NULL"
		}
		if x.V.T == heap.UnknownOID || x.V.T == heap.TextOID {
			return "'" + strings.ReplaceAll(x.V.S, "'", "''") + "'::text"
		}
		if x.V.T == heap.BoolOID {
			if x.V.I != 0 {
				return "true"
			}
			return "false"
		}
		return x.V.Text()
	case *Cast:
		return exprText(x.X) + "::" + x.Type.Name
	case *Func:
		if x.Name == "nextval" && len(x.Args) == 1 {
			if c, ok := x.Args[0].(*Const); ok {
				return "nextval('" + c.V.S + "'::regclass)"
			}
		}
		args := make([]string, len(x.Args))
		for i, a := range x.Args {
			args[i] = exprText(a)
		}
		return x.Name + "(" + strings.Join(args, ", ") + ")"
	}
	return "expression"
}

// selectItems splits the top-level select list of a catalog query.
func selectItems(q string) []string {
	i := strings.Index(q, "SELECT")
	j := strings.Index(q, "\nFROM")
	if i < 0 || j < 0 || j < i {
		return []string{"?column?"}
	}
	body := q[i+6 : j]
	var out []string
	depth, start := 0, 0
	for k := 0; k < len(body); k++ {
		switch body[k] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(body[start:k]))
				start = k + 1
			}
		}
	}
	return append(out, strings.TrimSpace(body[start:]))
}

// attItem answers one select-list item of psql's column query.
func attItem(it string, rel *engine.Relation, i int, c heap.Column) Value {
	null := Value{T: heap.TextOID, Null: true}
	switch {
	case strings.HasPrefix(it, "a.attname"):
		return tv(c.Name)
	case strings.Contains(it, "format_type"):
		return tv(formatType(c.Type))
	case strings.Contains(it, "pg_get_expr"):
		if m, ok := rel.Meta.(*relMeta); ok {
			if d, ok := m.defaults[i]; ok {
				return tv(exprText(d))
			}
		}
		return null
	case strings.HasPrefix(it, "a.attnotnull"):
		if c.NotNull {
			return tv("t")
		}
		return tv("f")
	case strings.HasPrefix(it, "a.attidentity"), strings.HasPrefix(it, "a.attgenerated"):
		return tv("")
	case strings.HasPrefix(it, "a.attstorage"):
		if c.Len() < 0 {
			return tv("x")
		}
		return tv("p")
	}
	return null
}
