package sql

import (
	"strconv"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

type parser struct {
	q    string
	toks []token
	i    int
}

// Parse splits a query string into statements.
func Parse(q string) ([]Stmt, *Error) {
	toks, err := lex(q)
	if err != nil {
		return nil, err
	}
	p := &parser{q: q, toks: toks}
	var out []Stmt
	for {
		for p.isPunct(";") {
			p.i++
		}
		if p.peek().k == tEOF {
			break
		}
		s, err := p.stmt()
		if err != nil {
			return nil, err
		}
		out = append(out, s)
		if !p.isPunct(";") && p.peek().k != tEOF {
			return nil, p.syntaxErr()
		}
	}
	return out, nil
}

func (p *parser) peek() token { return p.toks[p.i] }
func (p *parser) peekN(n int) token {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}
	return p.toks[len(p.toks)-1]
}
func (p *parser) next() token { t := p.toks[p.i]; p.i++; return t }
func (p *parser) cpos() int   { return charPos(p.q, p.peek().pos) }
func (p *parser) isKw(kw string) bool {
	t := p.peek()
	return t.k == tIdent && t.s == kw
}
func (p *parser) isPunct(s string) bool { t := p.peek(); return t.k == tPunct && t.s == s }
func (p *parser) isOp(s string) bool    { t := p.peek(); return t.k == tOp && t.s == s }
func (p *parser) acceptKw(kw string) bool {
	if p.isKw(kw) {
		p.i++
		return true
	}
	return false
}
func (p *parser) acceptPunct(s string) bool {
	if p.isPunct(s) {
		p.i++
		return true
	}
	return false
}

func (p *parser) syntaxErr() *Error {
	t := p.peek()
	if t.k == tEOF {
		return errf(CodeSyntax, charPos(p.q, t.pos), "syntax error at end of input")
	}
	txt := t.s
	if t.k == tStr {
		txt = "'" + t.s + "'"
	} else if t.k == tIdent {
		txt = p.q[t.pos : t.pos+len(t.s)]
	} else if t.k == tParam {
		txt = "$" + t.s
	}
	return errf(CodeSyntax, charPos(p.q, t.pos), "syntax error at or near \"%s\"", txt)
}

func (p *parser) expectKw(kw string) *Error {
	if !p.acceptKw(kw) {
		return p.syntaxErr()
	}
	return nil
}
func (p *parser) expectPunct(s string) *Error {
	if !p.acceptPunct(s) {
		return p.syntaxErr()
	}
	return nil
}

var reserved = map[string]bool{
	"select": true, "from": true, "where": true, "group": true, "having": true, "order": true,
	"limit": true, "offset": true, "and": true, "or": true, "not": true, "as": true, "on": true,
	"union": true, "returning": true, "set": true, "values": true, "into": true, "is": true,
	"in": true, "between": true, "like": true, "ilike": true, "case": true, "when": true, "then": true,
	"else": true, "end": true, "null": true, "true": true, "false": true, "join": true, "inner": true,
	"left": true, "right": true, "full": true, "cross": true, "using": true, "distinct": true, "all": true,
	"desc": true, "asc": true, "for": true, "window": true, "except": true, "intersect": true, "default": true,
	"isnull": true, "notnull": true, "natural": true, "nulls": true,
}

// ident accepts an identifier (unquoted non-reserved or quoted).
func (p *parser) ident() (string, int, *Error) {
	t := p.peek()
	if t.k == tQIdent || (t.k == tIdent && !reserved[t.s]) {
		p.i++
		return t.s, charPos(p.q, t.pos), nil
	}
	return "", 0, p.syntaxErr()
}

// qualifiedName accepts [schema.]name and drops public/pg_catalog schemas.
func (p *parser) qualifiedName() (string, int, *Error) {
	n, pos, err := p.ident()
	if err != nil {
		return "", 0, err
	}
	if p.isPunct(".") {
		p.i++
		m, _, err := p.ident()
		if err != nil {
			return "", 0, err
		}
		return m, pos, nil
	}
	return n, pos, nil
}

func (p *parser) stmt() (Stmt, *Error) {
	t := p.peek()
	if t.k == tPunct && t.s == "(" {
		return p.selectStmt()
	}
	if t.k != tIdent {
		return nil, p.syntaxErr()
	}
	switch t.s {
	case "select", "values":
		return p.selectStmt()
	case "insert":
		return p.insertStmt()
	case "update":
		return p.updateStmt()
	case "delete":
		return p.deleteStmt()
	case "create":
		return p.createStmt()
	case "drop":
		return p.dropStmt()
	case "begin", "start":
		p.i++
		p.acceptKw("transaction")
		p.acceptKw("work")
		return &TransStmt{Kind: "begin", Iso: p.isoLevel()}, nil
	case "commit", "end":
		p.i++
		p.acceptKw("transaction")
		p.acceptKw("work")
		return &TransStmt{Kind: "commit"}, nil
	case "rollback", "abort":
		p.i++
		p.acceptKw("transaction")
		p.acceptKw("work")
		if p.isKw("to") {
			return nil, unsupported(p.cpos(), "ROLLBACK TO SAVEPOINT")
		}
		return &TransStmt{Kind: "rollback"}, nil
	case "savepoint", "release":
		return nil, unsupported(charPos(p.q, t.pos), "SAVEPOINT")
	case "set":
		return p.setStmt()
	case "reset":
		p.i++
		n, _, err := p.ident()
		if err != nil {
			return nil, err
		}
		return &SetStmt{Name: n, Value: "default"}, nil
	case "show":
		p.i++
		var parts []string
		for p.peek().k == tIdent || p.isPunct(".") {
			parts = append(parts, p.next().s)
		}
		return &ShowStmt{Name: strings.Join(parts, "")}, nil
	case "vacuum", "analyze", "analyse", "checkpoint", "discard":
		p.i++
		for p.peek().k != tEOF && !p.isPunct(";") {
			p.i++
		}
		tag := strings.ToUpper(t.s)
		if tag == "ANALYSE" {
			tag = "ANALYZE"
		}
		if tag == "DISCARD" {
			tag = "DISCARD ALL"
		}
		return &UtilityStmt{Tag: tag}, nil
	case "copy":
		return p.copyStmt()
	case "truncate":
		p.i++
		p.acceptKw("table")
		var names []string
		for {
			n, _, err := p.qualifiedName()
			if err != nil {
				return nil, err
			}
			names = append(names, n)
			if !p.acceptPunct(",") {
				break
			}
		}
		return &TruncateStmt{Names: names}, nil
	}
	return nil, p.syntaxErr()
}

func (p *parser) isoLevel() string {
	for p.acceptKw("isolation") || p.isKw("read") {
		if p.acceptKw("level") || true {
			switch {
			case p.acceptKw("serializable"):
				return "serializable"
			case p.acceptKw("repeatable"):
				p.acceptKw("read")
				return "repeatable read"
			case p.acceptKw("read"):
				if p.acceptKw("committed") {
					return "read committed"
				}
				p.acceptKw("uncommitted")
				p.acceptKw("only")
				p.acceptKw("write")
				return "read committed"
			}
		}
	}
	return ""
}

func (p *parser) setStmt() (Stmt, *Error) {
	p.i++
	local := p.acceptKw("local")
	p.acceptKw("session")
	if p.acceptKw("transaction") || p.isKw("session") {
		for p.peek().k != tEOF && !p.isPunct(";") {
			p.i++
		}
		return &SetStmt{Name: "transaction", Value: ""}, nil
	}
	var parts []string
	for p.peek().k == tIdent || p.isPunct(".") {
		if p.isKw("to") {
			break
		}
		parts = append(parts, p.next().s)
	}
	if len(parts) == 0 {
		return nil, p.syntaxErr()
	}
	if !p.acceptKw("to") && !p.isOp("=") {
		return nil, p.syntaxErr()
	}
	if p.isOp("=") {
		p.i++
	}
	var vals []string
	for p.peek().k != tEOF && !p.isPunct(";") {
		t := p.next()
		if t.k == tPunct && t.s == "," {
			continue
		}
		vals = append(vals, t.s)
	}
	return &SetStmt{Name: strings.Join(parts, ""), Value: strings.Join(vals, ", "), Local: local}, nil
}

func (p *parser) createStmt() (Stmt, *Error) {
	p.i++
	temp := false
	for p.isKw("temp") || p.isKw("temporary") || p.isKw("unlogged") {
		temp = temp || !p.isKw("unlogged")
		p.i++
	}
	switch {
	case p.acceptKw("table"):
	case p.acceptKw("database"):
		n, _, err := p.ident()
		if err != nil {
			return nil, err
		}
		s := &CreateDatabaseStmt{Name: n}
		p.acceptKw("with")
		if p.acceptKw("owner") {
			p.isOp("=")
			if p.isOp("=") {
				p.i++
			}
			s.Owner, _, err = p.ident()
			if err != nil {
				return nil, err
			}
		}
		return s, nil
	case p.isKw("role") || p.isKw("user"):
		login := p.isKw("user")
		p.i++
		n, _, err := p.ident()
		if err != nil {
			return nil, err
		}
		s := &CreateRoleStmt{Name: n, Login: login}
		p.acceptKw("with")
		for p.peek().k == tIdent {
			switch {
			case p.acceptKw("login"):
				s.Login = true
			case p.acceptKw("password"):
				if p.peek().k != tStr {
					return nil, p.syntaxErr()
				}
				s.Password = p.next().s
			default:
				p.i++
			}
		}
		return s, nil
	default:
		return nil, unsupported(p.cpos(), "this CREATE statement")
	}
	s := &CreateTableStmt{Temp: temp}
	if p.acceptKw("if") {
		if err := p.expectKw("not"); err != nil {
			return nil, err
		}
		if err := p.expectKw("exists"); err != nil {
			return nil, err
		}
		s.IfNotExists = true
	}
	var err *Error
	if s.Name, _, err = p.qualifiedName(); err != nil {
		return nil, err
	}
	if p.acceptKw("as") {
		sel, err := p.selectStmt()
		if err != nil {
			return nil, err
		}
		return &CreateTableAsStmt{Name: s.Name, Select: sel}, nil
	}
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	for !p.isPunct(")") {
		if p.isKw("primary") || p.isKw("unique") || p.isKw("constraint") || p.isKw("check") || p.isKw("foreign") {
			return nil, unsupported(p.cpos(), "table constraints")
		}
		var c ColDef
		if c.Name, _, err = p.ident(); err != nil {
			return nil, err
		}
		if c.Type, err = p.typeName(); err != nil {
			return nil, err
		}
		for {
			switch {
			case p.acceptKw("not"):
				if err := p.expectKw("null"); err != nil {
					return nil, err
				}
				c.NotNull = true
				continue
			case p.acceptKw("null"):
				continue
			case p.acceptKw("default"):
				if c.Default, err = p.expr(); err != nil {
					return nil, err
				}
				continue
			case p.isKw("primary"):
				p.i++
				if err := p.expectKw("key"); err != nil {
					return nil, err
				}
				c.NotNull = true // the card has no indexes: PRIMARY KEY is kept as NOT NULL
				continue
			case p.acceptKw("unique"):
				continue
			}
			break
		}
		s.Cols = append(s.Cols, c)
		if !p.acceptPunct(",") {
			break
		}
	}
	if err := p.expectPunct(")"); err != nil {
		return nil, err
	}
	return s, nil
}

// typeName parses a type and maps it to a supported OID.
func (p *parser) typeName() (TypeName, *Error) {
	t := p.peek()
	if t.k != tIdent && t.k != tQIdent {
		return TypeName{}, p.syntaxErr()
	}
	pos := charPos(p.q, t.pos)
	p.i++
	name := t.s
	if name == "pg_catalog" && p.acceptPunct(".") {
		name = p.next().s
	}
	switch name {
	case "double":
		p.acceptKw("precision")
		name = "float8"
	case "character", "char":
		if p.acceptKw("varying") {
			name = "varchar"
		} else {
			name = "bpchar"
		}
	}
	if p.acceptPunct("(") { // typmod: varchar(20), numeric(10,2)
		for !p.isPunct(")") && p.peek().k != tEOF {
			p.i++
		}
		p.expectPunct(")")
	}
	if p.isPunct("[") {
		return TypeName{}, unsupported(p.cpos(), "array types")
	}
	return resolveType(name, pos), nil
}

func resolveType(name string, pos int) TypeName {
	tn := TypeName{Name: name, P: pos}
	switch name {
	case "int2", "smallint":
		tn.Name, tn.OID = "int2", heap.Int2OID
	case "int4", "int", "integer":
		tn.Name, tn.OID = "int4", heap.Int4OID
	case "int8", "bigint":
		tn.Name, tn.OID = "int8", heap.Int8OID
	case "bool", "boolean":
		tn.Name, tn.OID = "bool", heap.BoolOID
	case "text", "varchar", "name":
		tn.OID = heap.TextOID
		if name == "name" {
			tn.Name = "name"
		} else {
			tn.Name = "text"
		}
	case "serial", "serial4":
		tn.Name, tn.OID = "serial", heap.Int4OID
	case "bigserial", "serial8":
		tn.Name, tn.OID = "bigserial", heap.Int8OID
	case "smallserial", "serial2":
		tn.Name, tn.OID = "smallserial", heap.Int2OID
	case "float", "float4", "real":
		tn.Name = "float4"
	}
	return tn
}

// ---------------------------------------------------------------- SELECT

func (p *parser) selectStmt() (*SelectStmt, *Error) {
	if p.acceptPunct("(") {
		s, err := p.selectStmt()
		if err != nil {
			return nil, err
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
		return s, p.tail(s)
	}
	s := &SelectStmt{P: p.cpos()}
	if p.acceptKw("values") {
		for {
			row, err := p.parenList(true)
			if err != nil {
				return nil, err
			}
			s.Values = append(s.Values, row)
			if !p.acceptPunct(",") {
				break
			}
		}
		return s, p.tail(s)
	}
	if err := p.expectKw("select"); err != nil {
		return nil, err
	}
	if p.acceptKw("distinct") {
		s.Distinct = true
		if p.isKw("on") {
			return nil, unsupported(p.cpos(), "SELECT DISTINCT ON")
		}
	}
	p.acceptKw("all")
	if !p.isKw("from") && !p.isPunct(";") && p.peek().k != tEOF && !p.isPunct(")") {
		tl, err := p.targetList()
		if err != nil {
			return nil, err
		}
		s.Targets = tl
	}
	if p.isKw("into") {
		return nil, unsupported(p.cpos(), "SELECT INTO")
	}
	if p.acceptKw("from") {
		for {
			f, err := p.fromItem()
			if err != nil {
				return nil, err
			}
			s.From = append(s.From, f)
			if p.isKw("join") || p.isKw("inner") || p.isKw("left") || p.isKw("right") ||
				p.isKw("full") || p.isKw("cross") || p.isKw("natural") {
				return nil, unsupported(p.cpos(), "JOIN")
			}
			if !p.acceptPunct(",") {
				break
			}
		}
	}
	var err *Error
	if p.acceptKw("where") {
		if s.Where, err = p.expr(); err != nil {
			return nil, err
		}
	}
	if p.acceptKw("group") {
		if err := p.expectKw("by"); err != nil {
			return nil, err
		}
		for {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			s.GroupBy = append(s.GroupBy, e)
			if !p.acceptPunct(",") {
				break
			}
		}
	}
	if p.acceptKw("having") {
		if s.Having, err = p.expr(); err != nil {
			return nil, err
		}
	}
	return s, p.tail(s)
}

// tail parses ORDER BY, LIMIT and OFFSET, and rejects set operations.
func (p *parser) tail(s *SelectStmt) *Error {
	if p.isKw("union") || p.isKw("intersect") || p.isKw("except") {
		return unsupported(p.cpos(), "UNION, INTERSECT and EXCEPT")
	}
	if p.acceptKw("order") {
		if err := p.expectKw("by"); err != nil {
			return err
		}
		for {
			e, err := p.expr()
			if err != nil {
				return err
			}
			it := OrderItem{X: e}
			if p.acceptKw("desc") {
				it.Desc = true
			} else if p.isKw("using") {
				p.i++
				op := p.next()
				it.Desc = op.s == ">"
			} else {
				p.acceptKw("asc")
			}
			if p.acceptKw("nulls") {
				first := p.acceptKw("first")
				if !first {
					if err := p.expectKw("last"); err != nil {
						return err
					}
				}
				it.NullsSet, it.NullsFirst = true, first
			}
			s.OrderBy = append(s.OrderBy, it)
			if !p.acceptPunct(",") {
				break
			}
		}
	}
	for p.isKw("limit") || p.isKw("offset") {
		var err *Error
		if p.acceptKw("limit") {
			if p.acceptKw("all") {
				continue
			}
			if s.Limit, err = p.expr(); err != nil {
				return err
			}
		} else {
			p.i++
			if s.Offset, err = p.expr(); err != nil {
				return err
			}
			p.acceptKw("rows")
			p.acceptKw("row")
		}
	}
	if p.isKw("for") {
		return unsupported(p.cpos(), "SELECT FOR UPDATE/SHARE")
	}
	return nil
}

func (p *parser) targetList() ([]Target, *Error) {
	var out []Target
	for {
		var t Target
		if p.isOp("*") {
			t.X = &Star{P: p.cpos()}
			p.i++
		} else if (p.peek().k == tIdent || p.peek().k == tQIdent) && p.peekN(1).k == tPunct && p.peekN(1).s == "." &&
			p.peekN(2).k == tOp && p.peekN(2).s == "*" {
			t.X = &Star{Table: p.peek().s, P: p.cpos()}
			p.i += 3
		} else {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			t.X = e
			if p.acceptKw("as") {
				n := p.next()
				if n.k != tIdent && n.k != tQIdent {
					p.i--
					return nil, p.syntaxErr()
				}
				t.Alias = n.s
			} else if p.peek().k == tQIdent || (p.peek().k == tIdent && !reserved[p.peek().s]) {
				t.Alias = p.next().s
			}
		}
		out = append(out, t)
		if !p.acceptPunct(",") {
			return out, nil
		}
	}
}

func (p *parser) fromItem() (FromItem, *Error) {
	f := FromItem{P: p.cpos()}
	var err *Error
	if p.acceptPunct("(") {
		if f.Sub, err = p.selectStmt(); err != nil {
			return f, err
		}
		if err := p.expectPunct(")"); err != nil {
			return f, err
		}
	} else if (p.peek().k == tIdent || p.peek().k == tQIdent) && p.peekN(1).k == tPunct && p.peekN(1).s == "(" {
		x, err := p.primary()
		if err != nil {
			return f, err
		}
		fn, ok := x.(*Func)
		if !ok {
			return f, p.syntaxErr()
		}
		f.Func = fn
		f.Alias = fn.Name
	} else {
		p.acceptKw("only")
		if f.Table, f.P, err = p.qualifiedName(); err != nil {
			return f, err
		}
	}
	p.acceptKw("as")
	if p.peek().k == tQIdent || (p.peek().k == tIdent && !reserved[p.peek().s]) {
		f.Alias = p.next().s
		if p.acceptPunct("(") {
			for {
				n, _, err := p.ident()
				if err != nil {
					return f, err
				}
				f.ColAliases = append(f.ColAliases, n)
				if !p.acceptPunct(",") {
					break
				}
			}
			if err := p.expectPunct(")"); err != nil {
				return f, err
			}
		}
	}
	return f, nil
}

func (p *parser) parenList(allowDefault bool) ([]Expr, *Error) {
	if err := p.expectPunct("("); err != nil {
		return nil, err
	}
	var out []Expr
	for {
		if allowDefault && p.acceptKw("default") {
			out = append(out, nil)
		} else {
			e, err := p.expr()
			if err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		if !p.acceptPunct(",") {
			break
		}
	}
	return out, p.expectPunct(")")
}

// ---------------------------------------------------------------- DML

func (p *parser) insertStmt() (Stmt, *Error) {
	p.i++
	if err := p.expectKw("into"); err != nil {
		return nil, err
	}
	s := &InsertStmt{}
	var err *Error
	if s.Table, s.TableP, err = p.qualifiedName(); err != nil {
		return nil, err
	}
	if p.acceptKw("as") {
		if _, _, err = p.ident(); err != nil {
			return nil, err
		}
	}
	if p.isPunct("(") && !(p.peekN(1).k == tIdent && (p.peekN(1).s == "select" || p.peekN(1).s == "values")) {
		p.i++
		for {
			n, pos, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.Cols = append(s.Cols, n)
			s.ColPos = append(s.ColPos, pos)
			if !p.acceptPunct(",") {
				break
			}
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
	}
	switch {
	case p.acceptKw("default"):
		if err := p.expectKw("values"); err != nil {
			return nil, err
		}
		s.Values = [][]Expr{{}}
	case p.acceptKw("values"):
		for {
			row, err := p.parenList(true)
			if err != nil {
				return nil, err
			}
			s.Values = append(s.Values, row)
			if !p.acceptPunct(",") {
				break
			}
		}
		if err := p.tail(&SelectStmt{}); err != nil {
			return nil, err
		}
	default:
		if s.Select, err = p.selectStmt(); err != nil {
			return nil, err
		}
	}
	if p.isKw("on") {
		return nil, unsupported(p.cpos(), "INSERT ... ON CONFLICT")
	}
	if p.acceptKw("returning") {
		if s.Returning, err = p.targetList(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (p *parser) updateStmt() (Stmt, *Error) {
	p.i++
	s := &UpdateStmt{}
	var err *Error
	p.acceptKw("only")
	if s.Table, s.TableP, err = p.qualifiedName(); err != nil {
		return nil, err
	}
	p.acceptKw("as")
	if !p.isKw("set") && (p.peek().k == tIdent || p.peek().k == tQIdent) {
		s.Alias = p.next().s
	}
	if err := p.expectKw("set"); err != nil {
		return nil, err
	}
	for {
		if p.isPunct("(") {
			return nil, unsupported(p.cpos(), "multiple-column UPDATE")
		}
		n, pos, err := p.ident()
		if err != nil {
			return nil, err
		}
		if p.acceptPunct(".") { // alias.col
			if n, pos, err = p.ident(); err != nil {
				return nil, err
			}
		}
		if !p.isOp("=") {
			return nil, p.syntaxErr()
		}
		p.i++
		var x Expr
		if !p.acceptKw("default") {
			if x, err = p.expr(); err != nil {
				return nil, err
			}
		}
		s.Sets = append(s.Sets, SetClause{Col: n, X: x, P: pos})
		if !p.acceptPunct(",") {
			break
		}
	}
	if p.isKw("from") {
		return nil, unsupported(p.cpos(), "UPDATE ... FROM")
	}
	if p.acceptKw("where") {
		if p.isKw("current") {
			return nil, unsupported(p.cpos(), "WHERE CURRENT OF")
		}
		if s.Where, err = p.expr(); err != nil {
			return nil, err
		}
	}
	if p.acceptKw("returning") {
		if s.Returning, err = p.targetList(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (p *parser) deleteStmt() (Stmt, *Error) {
	p.i++
	if err := p.expectKw("from"); err != nil {
		return nil, err
	}
	s := &DeleteStmt{}
	var err *Error
	p.acceptKw("only")
	if s.Table, s.TableP, err = p.qualifiedName(); err != nil {
		return nil, err
	}
	p.acceptKw("as")
	if p.peek().k == tQIdent || (p.peek().k == tIdent && !reserved[p.peek().s]) {
		s.Alias = p.next().s
	}
	if p.isKw("using") {
		return nil, unsupported(p.cpos(), "DELETE ... USING")
	}
	if p.acceptKw("where") {
		if s.Where, err = p.expr(); err != nil {
			return nil, err
		}
	}
	if p.acceptKw("returning") {
		if s.Returning, err = p.targetList(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (p *parser) dropStmt() (Stmt, *Error) {
	p.i++
	if !p.acceptKw("table") {
		return nil, unsupported(p.cpos(), "this DROP statement")
	}
	s := &DropTableStmt{}
	if p.acceptKw("if") {
		if err := p.expectKw("exists"); err != nil {
			return nil, err
		}
		s.IfExists = true
	}
	for {
		n, _, err := p.qualifiedName()
		if err != nil {
			return nil, err
		}
		s.Names = append(s.Names, n)
		if !p.acceptPunct(",") {
			break
		}
	}
	p.acceptKw("cascade")
	p.acceptKw("restrict")
	return s, nil
}

// ---------------------------------------------------------------- expressions

func (p *parser) expr() (Expr, *Error) { return p.orExpr() }

func (p *parser) orExpr() (Expr, *Error) {
	l, err := p.andExpr()
	if err != nil {
		return nil, err
	}
	for p.isKw("or") {
		pos := p.cpos()
		p.i++
		r, err := p.andExpr()
		if err != nil {
			return nil, err
		}
		l = &BoolOp{And: false, L: l, R: r, P: pos}
	}
	return l, nil
}

func (p *parser) andExpr() (Expr, *Error) {
	l, err := p.notExpr()
	if err != nil {
		return nil, err
	}
	for p.isKw("and") {
		pos := p.cpos()
		p.i++
		r, err := p.notExpr()
		if err != nil {
			return nil, err
		}
		l = &BoolOp{And: true, L: l, R: r, P: pos}
	}
	return l, nil
}

func (p *parser) notExpr() (Expr, *Error) {
	if p.isKw("not") {
		pos := p.cpos()
		p.i++
		x, err := p.notExpr()
		if err != nil {
			return nil, err
		}
		return &Not{X: x, P: pos}, nil
	}
	return p.isExpr()
}

func (p *parser) isExpr() (Expr, *Error) {
	l, err := p.cmpExpr()
	if err != nil {
		return nil, err
	}
	for {
		pos := p.cpos()
		switch {
		case p.acceptKw("isnull"):
			l = &IsNull{X: l, P: pos}
		case p.acceptKw("notnull"):
			l = &IsNull{X: l, Not: true, P: pos}
		case p.acceptKw("is"):
			not := p.acceptKw("not")
			switch {
			case p.acceptKw("null"):
				l = &IsNull{X: l, Not: not, P: pos}
			case p.acceptKw("true"):
				l = &IsBool{X: l, What: "true", Not: not, P: pos}
			case p.acceptKw("false"):
				l = &IsBool{X: l, What: "false", Not: not, P: pos}
			case p.acceptKw("unknown"):
				l = &IsBool{X: l, What: "unknown", Not: not, P: pos}
			case p.acceptKw("distinct"):
				if err := p.expectKw("from"); err != nil {
					return nil, err
				}
				r, err := p.cmpExpr()
				if err != nil {
					return nil, err
				}
				l = &Distinct{L: l, R: r, Not: not, P: pos}
			default:
				return nil, p.syntaxErr()
			}
		default:
			return l, nil
		}
	}
}

var cmpOps = map[string]bool{"=": true, "<>": true, "<": true, ">": true, "<=": true, ">=": true}

func (p *parser) cmpExpr() (Expr, *Error) {
	l, err := p.likeExpr()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.k == tOp && cmpOps[t.s] {
		p.i++
		r, err := p.likeExpr()
		if err != nil {
			return nil, err
		}
		l = &Binary{Op: t.s, L: l, R: r, P: charPos(p.q, t.pos)}
		if t2 := p.peek(); t2.k == tOp && cmpOps[t2.s] {
			return nil, p.syntaxErr()
		}
	}
	return l, nil
}

func (p *parser) likeExpr() (Expr, *Error) {
	l, err := p.opExpr()
	if err != nil {
		return nil, err
	}
	pos := p.cpos()
	not := false
	if p.isKw("not") && (p.peekN(1).s == "between" || p.peekN(1).s == "in" || p.peekN(1).s == "like" || p.peekN(1).s == "ilike") {
		p.i++
		not = true
	}
	switch {
	case p.acceptKw("between"):
		p.acceptKw("symmetric")
		lo, err := p.opExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("and"); err != nil {
			return nil, err
		}
		hi, err := p.opExpr()
		if err != nil {
			return nil, err
		}
		return &Between{X: l, Lo: lo, Hi: hi, Not: not, P: pos}, nil
	case p.acceptKw("in"):
		if p.peekN(1).k == tIdent && p.peekN(1).s == "select" {
			return nil, unsupported(pos, "IN (subquery)")
		}
		list, err := p.parenList(false)
		if err != nil {
			return nil, err
		}
		return &In{X: l, List: list, Not: not, P: pos}, nil
	case p.isKw("like") || p.isKw("ilike"):
		il := p.next().s == "ilike"
		r, err := p.opExpr()
		if err != nil {
			return nil, err
		}
		return &Like{X: l, Pat: r, Not: not, ILike: il, P: pos}, nil
	}
	return l, nil
}

func (p *parser) opExpr() (Expr, *Error) {
	l, err := p.addExpr()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.k != tOp || cmpOps[t.s] || t.s == "+" || t.s == "-" || t.s == "*" || t.s == "/" || t.s == "%" || t.s == "^" {
			return l, nil
		}
		p.i++
		r, err := p.addExpr()
		if err != nil {
			return nil, err
		}
		l = &Binary{Op: t.s, L: l, R: r, P: charPos(p.q, t.pos)}
	}
}

func (p *parser) addExpr() (Expr, *Error) {
	l, err := p.mulExpr()
	if err != nil {
		return nil, err
	}
	for p.isOp("+") || p.isOp("-") {
		t := p.next()
		r, err := p.mulExpr()
		if err != nil {
			return nil, err
		}
		l = &Binary{Op: t.s, L: l, R: r, P: charPos(p.q, t.pos)}
	}
	return l, nil
}

func (p *parser) mulExpr() (Expr, *Error) {
	l, err := p.powExpr()
	if err != nil {
		return nil, err
	}
	for p.isOp("*") || p.isOp("/") || p.isOp("%") {
		t := p.next()
		r, err := p.powExpr()
		if err != nil {
			return nil, err
		}
		l = &Binary{Op: t.s, L: l, R: r, P: charPos(p.q, t.pos)}
	}
	return l, nil
}

func (p *parser) powExpr() (Expr, *Error) {
	l, err := p.unary()
	if err != nil {
		return nil, err
	}
	for p.isOp("^") {
		t := p.next()
		r, err := p.unary()
		if err != nil {
			return nil, err
		}
		l = &Binary{Op: t.s, L: l, R: r, P: charPos(p.q, t.pos)}
	}
	return l, nil
}

func (p *parser) unary() (Expr, *Error) {
	if p.isOp("-") || p.isOp("+") || p.isOp("@") || p.isOp("~") {
		t := p.next()
		x, err := p.unary()
		if err != nil {
			return nil, err
		}
		pos := charPos(p.q, t.pos)
		if c, ok := x.(*Const); ok && t.s == "-" && c.Lit && c.V.isIntLit() {
			// gram.y doNegate: fold the sign into the constant
			return negConst(c, pos), nil
		}
		if c, ok := x.(*Const); ok && t.s == "-" && c.Lit && c.V.T == heap.NumericOID {
			return &Const{V: Value{T: heap.NumericOID, S: "-" + c.V.S}, P: pos, Lit: true}, nil
		}
		if t.s == "+" {
			return x, nil
		}
		return &Unary{Op: t.s, X: x, P: pos}, nil
	}
	return p.postfix()
}

func (p *parser) postfix() (Expr, *Error) {
	x, err := p.primary()
	if err != nil {
		return nil, err
	}
	for p.isPunct("::") {
		pos := p.cpos()
		p.i++
		tn, err := p.typeName()
		if err != nil {
			return nil, err
		}
		x = &Cast{X: x, Type: tn, P: pos}
	}
	return x, nil
}

func (p *parser) primary() (Expr, *Error) {
	t := p.peek()
	pos := charPos(p.q, t.pos)
	switch t.k {
	case tInt:
		p.i++
		v, ok := parseIntLiteral(t.s)
		if !ok {
			return nil, errf(CodeSyntax, pos, "trailing junk after numeric literal at or near \"%s\"", t.s)
		}
		return &Const{V: v, P: pos, Lit: true}, nil
	case tNum:
		p.i++
		return &Const{V: Value{T: heap.NumericOID, S: strings.ReplaceAll(t.s, "_", "")}, P: pos, Lit: true}, nil
	case tStr:
		p.i++
		return &Const{V: Value{T: heap.UnknownOID, S: t.s}, P: pos, Lit: true}, nil
	case tParam:
		p.i++
		n, _ := strconv.Atoi(t.s)
		return &Param{N: n, P: pos}, nil
	case tPunct:
		if t.s == "(" {
			p.i++
			if p.isKw("select") || p.isKw("values") {
				return nil, unsupported(pos, "scalar subqueries")
			}
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			if p.isPunct(",") {
				return nil, unsupported(pos, "row constructors")
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			return x, nil
		}
		return nil, p.syntaxErr()
	case tIdent, tQIdent:
	default:
		return nil, p.syntaxErr()
	}
	if t.k == tIdent {
		switch t.s {
		case "null":
			p.i++
			return &Const{V: Value{T: heap.UnknownOID, Null: true}, P: pos, Lit: true}, nil
		case "true", "false":
			p.i++
			return &Const{V: Value{T: heap.BoolOID, I: b2i(t.s == "true")}, P: pos}, nil
		case "case":
			return p.caseExpr()
		case "cast":
			p.i++
			if err := p.expectPunct("("); err != nil {
				return nil, err
			}
			x, err := p.expr()
			if err != nil {
				return nil, err
			}
			if err := p.expectKw("as"); err != nil {
				return nil, err
			}
			tn, err := p.typeName()
			if err != nil {
				return nil, err
			}
			if err := p.expectPunct(")"); err != nil {
				return nil, err
			}
			return &Cast{X: x, Type: tn, P: pos}, nil
		case "exists", "array":
			return nil, unsupported(pos, strings.ToUpper(t.s))
		case "current_user", "session_user", "user", "current_catalog", "current_schema":
			if !(p.peekN(1).k == tPunct && p.peekN(1).s == "(") {
				p.i++
				return &Func{Name: t.s, P: pos}, nil
			}
		}
		if reserved[t.s] {
			return nil, p.syntaxErr()
		}
		// typed literal: int4 '1', double precision '1.5'
		if n := p.peekN(1); n.k == tStr || (t.s == "double" && p.peekN(1).s == "precision" && p.peekN(2).k == tStr) {
			tn, err := p.typeName()
			if err != nil {
				return nil, err
			}
			s := p.next()
			return &Cast{X: &Const{V: Value{T: heap.UnknownOID, S: s.s}, P: charPos(p.q, s.pos)}, Type: tn, P: pos}, nil
		}
	}
	p.i++
	name := t.s
	// function call
	if p.isPunct("(") {
		p.i++
		f := &Func{Name: name, P: pos}
		if p.isOp("*") {
			p.i++
			f.Star = true
		} else if !p.isPunct(")") {
			if p.acceptKw("distinct") {
				f.Distinct = true
			}
			p.acceptKw("all")
			for {
				a, err := p.expr()
				if err != nil {
					return nil, err
				}
				f.Args = append(f.Args, a)
				if !p.acceptPunct(",") {
					break
				}
			}
		}
		if p.isKw("order") {
			return nil, unsupported(p.cpos(), "ordered aggregates")
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
		if p.isKw("over") || p.isKw("filter") {
			return nil, unsupported(p.cpos(), "window functions and FILTER")
		}
		return f, nil
	}
	if p.isPunct(".") {
		p.i++
		if name == "pg_catalog" {
			return p.primary()
		}
		if p.isOp("*") {
			return nil, p.syntaxErr()
		}
		col, _, err := p.ident()
		if err != nil {
			return nil, err
		}
		if p.isPunct(".") {
			return nil, unsupported(pos, "three-part column references")
		}
		return &ColRef{Table: name, Name: col, P: pos}, nil
	}
	return &ColRef{Name: name, P: pos}, nil
}

func (p *parser) caseExpr() (Expr, *Error) {
	c := &Case{P: p.cpos()}
	p.i++
	var err *Error
	if !p.isKw("when") {
		if c.Arg, err = p.expr(); err != nil {
			return nil, err
		}
	}
	for p.acceptKw("when") {
		w, err := p.expr()
		if err != nil {
			return nil, err
		}
		if err := p.expectKw("then"); err != nil {
			return nil, err
		}
		r, err := p.expr()
		if err != nil {
			return nil, err
		}
		c.Whens = append(c.Whens, [2]Expr{w, r})
	}
	if len(c.Whens) == 0 {
		return nil, p.syntaxErr()
	}
	if p.acceptKw("else") {
		if c.Else, err = p.expr(); err != nil {
			return nil, err
		}
	}
	return c, p.expectKw("end")
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func (p *parser) copyStmt() (Stmt, *Error) {
	p.i++
	s := &CopyStmt{}
	var err *Error
	if p.isPunct("(") {
		return nil, unsupported(p.cpos(), "COPY (query)")
	}
	if s.Table, s.TableP, err = p.qualifiedName(); err != nil {
		return nil, err
	}
	if p.acceptPunct("(") {
		for {
			n, _, err := p.ident()
			if err != nil {
				return nil, err
			}
			s.Cols = append(s.Cols, n)
			if !p.acceptPunct(",") {
				break
			}
		}
		if err := p.expectPunct(")"); err != nil {
			return nil, err
		}
	}
	if !p.acceptKw("from") {
		return nil, unsupported(p.cpos(), "COPY TO")
	}
	if p.peek().k != tStr {
		return nil, unsupported(p.cpos(), "COPY FROM STDIN or PROGRAM")
	}
	s.File = p.next().s
	if p.peek().k != tEOF && !p.isPunct(";") {
		return nil, unsupported(p.cpos(), "COPY options")
	}
	return s, nil
}
