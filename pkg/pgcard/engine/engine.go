package engine

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// Relation is a heap table: its attributes and its 8 KB pages in card DRAM.
type Relation struct {
	Oid   uint32
	Name  string
	Cols  []heap.Column
	Pages [][]byte
	Owner string
	Meta  any // SQL-layer metadata (column defaults)
}

// Database is one tenant database on the card, with its own catalog.
type Database struct {
	Name   string
	Oid    uint32
	Owner  string
	Tables map[string]*Relation // by lower-case name
	Seqs   map[string]int64     // sequences behind SERIAL columns: last value
}

// User is a login role.
type User struct {
	Name     string
	Password string // empty: trust
	Super    bool
	DBs      map[string]string // database -> "admin" or "readonly"; ignored for superusers
}

// Access reports whether the role may connect to db and whether it is read-only there.
func (u *User) Access(db string) (ok, readOnly bool) {
	if u.Super {
		return true, false
	}
	m, ok := u.DBs[db]
	return ok, m == "readonly"
}

// Grant sets the role's access mode on a database.
func (u *User) Grant(db, mode string) { u.DBs[db] = mode }

// Engine is the card firmware state shared by all sessions.
type Engine struct {
	Mu    sync.Mutex
	Card  *pgcard.Card
	Xacts *XactMgr
	WAL   *WAL
	DBs   map[string]*Database
	Users map[string]*User
	oid   uint32
	// MaxBytes limits the heap size of the instance (spec.size); 0 = no limit.
	MaxBytes int64
	Name     string
}

// New creates the engine with the default "postgres" database and superuser.
func New(card *pgcard.Card, dataDir string) (*Engine, error) {
	e := &Engine{Card: card, DBs: map[string]*Database{}, Users: map[string]*User{}, oid: 16384}
	e.Xacts = newXactMgr(&e.Mu)
	w, err := openWAL(card, dataDir)
	if err != nil {
		return nil, err
	}
	e.WAL = w
	e.DBs["postgres"] = &Database{Name: "postgres", Oid: 5, Owner: "postgres", Tables: map[string]*Relation{}}
	e.Users["postgres"] = &User{Name: "postgres", Super: true}
	return e, nil
}

// NewOid allocates an object id (FirstNormalObjectId and up).
func (e *Engine) NewOid() uint32 { e.oid++; return e.oid }

// CreateDatabase adds a tenant database; it is idempotent.
func (e *Engine) CreateDatabase(name, owner string) (*Database, bool) {
	if d, ok := e.DBs[name]; ok {
		return d, false
	}
	d := &Database{Name: name, Oid: e.NewOid(), Owner: owner, Tables: map[string]*Relation{}}
	e.DBs[name] = d
	return d, true
}

// EnsureUser creates a role or updates its password.
func (e *Engine) EnsureUser(name, password string) *User {
	u, ok := e.Users[name]
	if !ok {
		u = &User{Name: name, DBs: map[string]string{}}
		e.Users[name] = u
	}
	u.Password = password
	return u
}

// SortedTables lists the relations of a database by name.
func (d *Database) SortedTables() []*Relation {
	out := make([]*Relation, 0, len(d.Tables))
	for _, r := range d.Tables {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Lookup finds a relation by name (case-insensitive, as identifiers are folded).
func (d *Database) Lookup(name string) *Relation { return d.Tables[strings.ToLower(name)] }

// TID is a tuple identifier (block, offset).
type TID struct {
	Blk uint32
	Off uint16
}

func (r *Relation) tuple(t TID) []byte { return heap.Tuple(r.Pages[t.Blk], int(t.Off)) }

// Tuple returns the tuple bytes at tid.
func (r *Relation) Tuple(t TID) []byte { return r.tuple(t) }

func walTuplePayload(rel uint32, t TID, tup []byte) []byte {
	p := make([]byte, 10, 10+len(tup))
	binary.LittleEndian.PutUint32(p[0:], rel)
	binary.LittleEndian.PutUint32(p[4:], t.Blk)
	binary.LittleEndian.PutUint16(p[8:], t.Off)
	return append(p, tup...)
}

// Insert is heap_insert: forms the tuple with xmin=xid, cmin=cid, places it in
// the last page with room (or a new page), logs it and stamps pd_lsn.
func (e *Engine) Insert(r *Relation, vals []heap.Datum, xid, cid uint32, infomask uint16) (TID, error) {
	tup := heap.Form(r.Cols, vals, xid, 0, cid, heap.XmaxInvalid|infomask)
	if heap.Align(len(tup), heap.MaxAlign)+heap.ItemIDLen > heap.BlockSize-heap.PageHeaderLen {
		return TID{}, fmt.Errorf("row is too big: size %d, maximum size %d", len(tup), 8160)
	}
	var blk int
	if n := len(r.Pages); e.MaxBytes > 0 && (n == 0 || heap.FreeSpace(r.Pages[n-1]) < heap.Align(len(tup), heap.MaxAlign)) &&
		e.heapBytes()+heap.BlockSize > e.MaxBytes {
		return TID{}, ErrQuota
	}
	if n := len(r.Pages); n > 0 && heap.FreeSpace(r.Pages[n-1]) >= heap.Align(len(tup), heap.MaxAlign) {
		blk = n - 1
	} else {
		r.Pages = append(r.Pages, heap.NewPage())
		blk = len(r.Pages) - 1
	}
	off := heap.AddItem(r.Pages[blk], tup)
	tid := TID{uint32(blk), uint16(off)}
	t := r.tuple(tid)
	heap.SetCtid(t, tid.Blk, tid.Off)
	lsn := e.WAL.Insert(xid, RmHeap, XlogHeapInsert, walTuplePayload(r.Oid, tid, t))
	heap.SetLSN(r.Pages[blk], lsn)
	return tid, nil
}

// MarkDeleted sets t_xmax on an existing version (heap_delete, or the old
// version in heap_update). If the same transaction inserted the tuple, t_cid
// becomes a combo command id.
func (e *Engine) MarkDeleted(r *Relation, tid TID, b *Backend, newTID *TID) {
	t := r.tuple(tid)
	im := heap.Infomask(t)
	im &^= heap.XmaxCommitted | heap.XmaxInvalid | heap.XmaxIsMulti | heap.XmaxLockOnly | heap.LockMask
	if heap.Xmin(t) == b.Xid {
		cmin := b.cmin(t)
		heap.SetCid(t, b.ComboCid(cmin, b.Cid))
		im |= heap.ComboCID
	} else {
		heap.SetCid(t, b.Cid)
		im &^= heap.ComboCID
	}
	heap.SetXmax(t, b.Xid)
	heap.SetInfomask(t, im)
	info := uint8(XlogHeapDelete)
	if newTID == nil {
		// heap_delete always sets HEAP_KEYS_UPDATED
		heap.SetInfomask2(t, heap.Infomask2(t)|heap.KeysUpdated)
	} else {
		// heap_update: the card has no indexes, so no key column changes and
		// a new version on the same page is a HOT update, as in PostgreSQL
		heap.SetCtid(t, newTID.Blk, newTID.Off)
		info = XlogHeapUpdate
		if newTID.Blk == tid.Blk {
			heap.SetInfomask2(t, heap.Infomask2(t)|heap.HotUpdated)
			nt := r.tuple(*newTID)
			heap.SetInfomask2(nt, heap.Infomask2(nt)|heap.OnlyTuple)
		}
	}
	heap.SetPrunable(r.Pages[tid.Blk], b.Xid)
	lsn := e.WAL.Insert(b.Xid, RmHeap, info, walTuplePayload(r.Oid, tid, nil))
	heap.SetLSN(r.Pages[tid.Blk], lsn)
}

// Commit or abort a transaction: WAL record, flush, pg_xact.
func (e *Engine) EndXact(xid uint32, commit bool) {
	if xid == 0 {
		return
	}
	info := uint8(XlogXactAbort)
	if commit {
		info = XlogXactCommit
	}
	e.WAL.Insert(xid, RmXact, info, nil)
	if commit {
		e.WAL.Flush()
	}
	e.Xacts.End(xid, commit)
}

// ErrQuota is returned when an insert would grow the instance beyond MaxBytes.
var ErrQuota = fmt.Errorf("could not extend relation: the instance size limit on the card is exceeded")

func (e *Engine) heapBytes() int64 {
	var n int64
	for _, d := range e.DBs {
		for _, r := range d.Tables {
			n += int64(len(r.Pages)) * heap.BlockSize
		}
	}
	return n
}
