package sql

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/tym83/siliconetes/pkg/pgcard/engine"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// Column describes one result column (RowDescription field).
type Column struct {
	Name  string
	Type  uint32
	RelID uint32
	AttNo int16
}

// Result is the outcome of one statement.
type Result struct {
	Cols    []Column // nil for statements without a row set
	Rows    [][]Value
	Tag     string
	Notices []*Error
}

// Plan is an analyzed statement ready to run with parameters.
type Plan struct {
	Cols       []Column
	ParamTypes []uint32
	run        func(params []Value) (*Result, *Error)
	stmt       Stmt
}

// Session is one client connection to a database on the card.
type Session struct {
	e        *engine.Engine
	db       *engine.Database
	user     string
	pid      int
	readOnly bool

	xid     uint32 // assigned lazily at the first write
	inBlock bool
	failed  bool
	cid     uint32
	wrote   bool // the current command wrote (CommandCounterIncrement)
	iso     string
	blkIso  string
	rrSnap  *engine.Snapshot
	combos  [][2]uint32

	settings map[string]string
	LastScan engine.ScanStats
	notices  []*Error
}

var pidSeq int32 = 1000

// NewSession opens a session on database db for user.
func NewSession(e *engine.Engine, db *engine.Database, user string, readOnly bool) *Session {
	return &Session{e: e, db: db, user: user, readOnly: readOnly, pid: int(atomic.AddInt32(&pidSeq, 1)),
		settings: map[string]string{}}
}

// PID is the backend process id reported in BackendKeyData.
func (s *Session) PID() int { return s.pid }

// TxStatus is the ReadyForQuery status byte.
func (s *Session) TxStatus() byte {
	switch {
	case s.failed:
		return 'E'
	case s.inBlock:
		return 'T'
	}
	return 'I'
}

func (s *Session) ensureXid() uint32 {
	if s.xid == 0 {
		s.xid = s.e.Xacts.Assign()
	}
	return s.xid
}

func (s *Session) notice(format string, a ...any) {
	s.notices = append(s.notices, &Error{Severity: "NOTICE", Code: "00000", Msg: fmt.Sprintf(format, a...)})
}

func (s *Session) warning(format string, a ...any) {
	s.notices = append(s.notices, &Error{Severity: "WARNING", Code: "25001", Msg: fmt.Sprintf(format, a...)})
}

// backend builds the visibility context for the next command.
func (s *Session) backend() *engine.Backend {
	var snap engine.Snapshot
	if s.inBlock && (s.blkIso == "repeatable read" || s.blkIso == "serializable") {
		if s.rrSnap == nil {
			sn := s.e.Xacts.TakeSnapshot(s.xid)
			s.rrSnap = &sn
		}
		snap = *s.rrSnap
	} else {
		snap = s.e.Xacts.TakeSnapshot(s.xid)
	}
	return &engine.Backend{Snap: snap, Xid: s.xid, Cid: s.cid, Combos: s.combos}
}

func (s *Session) endXact(commit bool) {
	s.e.EndXact(s.xid, commit)
	s.xid, s.cid, s.inBlock, s.failed, s.rrSnap, s.combos, s.blkIso = 0, 0, false, false, nil, nil, ""
}

// Exec runs a simple-protocol query string, one Result per statement. On an
// error the results of the preceding statements are returned with it.
func (s *Session) Exec(q string) (out []*Result, err *Error) {
	defer recoverInternal(&err)
	if r, ok := s.catalogQuery(q); ok {
		return []*Result{r}, nil
	}
	stmts, err := Parse(q)
	if err != nil {
		s.abortOnErrorLocked()
		return nil, err
	}
	if len(stmts) == 0 {
		return []*Result{{Tag: ""}}, nil
	}
	for _, st := range stmts {
		p, err := s.Prepare(st)
		if err != nil {
			s.abortOnErrorLocked()
			return out, err
		}
		r, err := s.Run(p, nil)
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

// PrepareQuery parses and analyzes a single-statement query (extended protocol).
func (s *Session) PrepareQuery(q string) (*Plan, *Error) {
	if r, ok := s.catalogQuery(q); ok {
		return &Plan{Cols: r.Cols, run: func([]Value) (*Result, *Error) { return r, nil }}, nil
	}
	stmts, err := Parse(q)
	if err != nil {
		return nil, err
	}
	if len(stmts) == 0 {
		return &Plan{run: func([]Value) (*Result, *Error) { return &Result{}, nil }, stmt: &EmptyStmt{}}, nil
	}
	if len(stmts) > 1 {
		return nil, errf(CodeSyntax, 0, "cannot insert multiple commands into a prepared statement")
	}
	return s.Prepare(stmts[0])
}

func (s *Session) abortOnErrorLocked() {
	s.e.Mu.Lock()
	defer s.e.Mu.Unlock()
	s.abortOnError()
}

func (s *Session) abortOnError() {
	if s.inBlock {
		s.failed = true
	} else if s.xid != 0 {
		s.endXact(false)
	}
}

// Prepare analyzes one statement under the engine lock.
func (s *Session) Prepare(st Stmt) (p *Plan, err *Error) {
	s.e.Mu.Lock()
	defer s.e.Mu.Unlock()
	defer recoverInternal(&err)
	if s.failed {
		if t, ok := st.(*TransStmt); !ok || t.Kind == "begin" {
			return nil, errf(CodeInFailedXact, 0, "current transaction is aborted, commands ignored until end of transaction block")
		}
	}
	p, err = s.plan(st)
	if err != nil {
		return nil, err
	}
	p.stmt = st
	return p, nil
}

// recoverInternal turns a firmware panic into an internal error for the
// client instead of taking the card down.
func recoverInternal(err **Error) {
	if r := recover(); r != nil {
		*err = errf("XX000", 0, "internal error in the card firmware: %v", r)
	}
}

// Run executes a prepared plan with parameters and handles implicit
// transactions: outside a block every statement commits on success.
func (s *Session) Run(p *Plan, params []Value) (res *Result, rerr *Error) {
	s.e.Mu.Lock()
	defer s.e.Mu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			rerr = errf("XX000", 0, "internal error in the card firmware: %v", r)
			res = nil
			s.abortOnError()
		}
	}()
	s.notices = nil
	if s.failed {
		if t, ok := p.stmt.(*TransStmt); !ok || t.Kind == "begin" {
			return nil, errf(CodeInFailedXact, 0, "current transaction is aborted, commands ignored until end of transaction block")
		}
	}
	s.wrote = false
	r, err := p.run(params)
	if _, isTrans := p.stmt.(*TransStmt); isTrans {
		if r != nil {
			r.Notices = append(s.notices, r.Notices...)
		}
		return r, err
	}
	if err != nil {
		s.abortOnError()
		if len(s.notices) > 0 {
			err.Detail = strings.TrimSpace(err.Detail)
		}
		return nil, err
	}
	if s.wrote {
		s.cid++ // CommandCounterIncrement
	}
	if !s.inBlock && s.xid != 0 {
		s.endXact(true)
	} else if !s.inBlock {
		s.cid = 0
	}
	r.Notices = append(s.notices, r.Notices...)
	return r, nil
}

// plan dispatches on the statement type.
func (s *Session) plan(st Stmt) (*Plan, *Error) {
	switch st := st.(type) {
	case *SelectStmt:
		return s.planSelect(st)
	case *InsertStmt:
		return s.planInsert(st)
	case *UpdateStmt:
		return s.planUpdate(st)
	case *DeleteStmt:
		return s.planDelete(st)
	case *CreateTableStmt:
		return s.simple(func() (*Result, *Error) { return s.createTable(st) }), nil
	case *DropTableStmt:
		return s.simple(func() (*Result, *Error) { return s.dropTable(st) }), nil
	case *CopyStmt:
		return s.simple(func() (*Result, *Error) { return s.copyFrom(st) }), nil
	case *CreateTableAsStmt:
		return s.planCreateAs(st)
	case *TruncateStmt:
		return s.simple(func() (*Result, *Error) { return s.truncate(st) }), nil
	case *TransStmt:
		return s.simple(func() (*Result, *Error) { return s.trans(st) }), nil
	case *SetStmt:
		return s.simple(func() (*Result, *Error) { return s.set(st) }), nil
	case *ShowStmt:
		return s.planShow(st)
	case *UtilityStmt:
		return s.simple(func() (*Result, *Error) { return &Result{Tag: st.Tag}, nil }), nil
	case *CreateDatabaseStmt:
		return s.simple(func() (*Result, *Error) {
			if _, ok := s.e.DBs[st.Name]; ok {
				return nil, errf("42P04", 0, "database \"%s\" already exists", st.Name)
			}
			owner := st.Owner
			if owner == "" {
				owner = s.user
			}
			s.e.CreateDatabase(st.Name, owner)
			return &Result{Tag: "CREATE DATABASE"}, nil
		}), nil
	case *CreateRoleStmt:
		return s.simple(func() (*Result, *Error) {
			if _, ok := s.e.Users[st.Name]; ok {
				return nil, errf("42710", 0, "role \"%s\" already exists", st.Name)
			}
			s.e.EnsureUser(st.Name, st.Password)
			if st.Login {
				return &Result{Tag: "CREATE ROLE"}, nil
			}
			return &Result{Tag: "CREATE ROLE"}, nil
		}), nil
	case *EmptyStmt:
		return s.simple(func() (*Result, *Error) { return &Result{}, nil }), nil
	}
	return nil, unsupported(0, "this statement")
}

func (s *Session) simple(f func() (*Result, *Error)) *Plan {
	return &Plan{run: func([]Value) (*Result, *Error) { return f() }}
}

func (s *Session) trans(st *TransStmt) (*Result, *Error) {
	switch st.Kind {
	case "begin":
		if s.inBlock {
			s.warning("there is already a transaction in progress")
		} else {
			s.inBlock = true
			s.blkIso = st.Iso
			if s.blkIso == "" {
				s.blkIso = s.settings["default_transaction_isolation"]
			}
		}
		return &Result{Tag: "BEGIN"}, nil
	case "commit":
		tag := "COMMIT"
		if !s.inBlock {
			s.warning("there is no transaction in progress")
		}
		if s.failed {
			tag = "ROLLBACK"
			s.endXact(false)
		} else {
			s.endXact(true)
		}
		return &Result{Tag: tag}, nil
	}
	if !s.inBlock {
		s.warning("there is no transaction in progress")
	}
	s.endXact(false)
	return &Result{Tag: "ROLLBACK"}, nil
}

func (s *Session) set(st *SetStmt) (*Result, *Error) {
	if st.Name == "transaction" {
		return &Result{Tag: "SET"}, nil
	}
	v := strings.Trim(st.Value, "'")
	if strings.EqualFold(v, "default") {
		delete(s.settings, st.Name)
	} else {
		s.settings[st.Name] = v
	}
	return &Result{Tag: "SET"}, nil
}

func (s *Session) planShow(st *ShowStmt) (*Plan, *Error) {
	name := st.Name
	val := func() string {
		if v, ok := s.settings[name]; ok {
			return v
		}
		switch name {
		case "server_version":
			return ServerVersion
		case "server_encoding", "client_encoding":
			return "UTF8"
		case "transaction_isolation", "default_transaction_isolation":
			if s.inBlock && s.blkIso != "" && name == "transaction_isolation" {
				return s.blkIso
			}
			return "read committed"
		case "search_path":
			return `"$user", public`
		case "datestyle":
			return "ISO, MDY"
		case "timezone":
			return "UTC"
		case "standard_conforming_strings":
			return "on"
		case "siliconetes.last_scan":
			return s.LastScan.String()
		case "siliconetes.card_stats":
			cs := s.e.Card.Stats()
			return fmt.Sprintf("cycles=%d dma=%d scan=%d crc=%d pages=%d scans=%d tuples=%d wal_records=%d wal_crc_cycles=%d",
				cs.Cycles, cs.DMACycles, cs.ScanCycles, cs.CRCCycles, cs.PagesLoaded, cs.Scans, cs.Tuples,
				s.e.WAL.Records, s.e.WAL.CRCCycles)
		}
		return ""
	}
	return &Plan{Cols: []Column{{Name: name, Type: heap.TextOID}}, run: func([]Value) (*Result, *Error) {
		return &Result{Cols: []Column{{Name: name, Type: heap.TextOID}},
			Rows: [][]Value{{{T: heap.TextOID, S: val()}}}, Tag: "SHOW"}, nil
	}}, nil
}

func (s *Session) scanNotice(st engine.ScanStats, rel string) {
	s.LastScan = st
	if s.settings["siliconetes.scan_notice"] == "on" {
		s.notice("%s: %s", rel, st.String())
	}
}

// Close ends the session: an open transaction is rolled back, as when a
// PostgreSQL backend exits.
func (s *Session) Close() {
	s.e.Mu.Lock()
	defer s.e.Mu.Unlock()
	if s.xid != 0 {
		s.e.EndXact(s.xid, false)
	}
	s.xid, s.inBlock, s.failed = 0, false, false
}
