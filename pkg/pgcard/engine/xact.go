// Package engine is the storage and transaction core of the PostgreSQL card
// firmware: heap relations in real 8 KB pages, transaction ids with a commit
// log, MVCC snapshots, a WAL whose record CRC is computed by the card, and
// sequential scans that run through the Verilated scan_filter and mvcc_vis.
package engine

import (
	"sync"

	"github.com/tym83/siliconetes/pkg/pgcard"
)

// Transaction status in the commit log (pg_xact).
const (
	XactInProgress = 0
	XactCommitted  = 1
	XactAborted    = 2
)

// FirstNormalXid is FirstNormalTransactionId.
const FirstNormalXid = 3

// XactMgr hands out xids, keeps pg_xact and the set of running transactions.
// All methods are called with the engine lock held.
type XactMgr struct {
	next    uint32
	clog    map[uint32]uint8
	running map[uint32]bool
	done    *sync.Cond // broadcast when a transaction ends
}

func newXactMgr(mu *sync.Mutex) *XactMgr {
	return &XactMgr{next: FirstNormalXid, clog: map[uint32]uint8{}, running: map[uint32]bool{}, done: sync.NewCond(mu)}
}

// Assign allocates a new xid (GetNewTransactionId).
func (m *XactMgr) Assign() uint32 {
	x := m.next
	m.next++
	m.clog[x] = XactInProgress
	m.running[x] = true
	return x
}

// End records commit or abort in pg_xact and wakes waiters.
func (m *XactMgr) End(xid uint32, committed bool) {
	if committed {
		m.clog[xid] = XactCommitted
	} else {
		m.clog[xid] = XactAborted
	}
	delete(m.running, xid)
	m.done.Broadcast()
}

// Status returns the pg_xact status of xid; xids below FirstNormalXid count as committed.
func (m *XactMgr) Status(xid uint32) uint8 {
	if xid < FirstNormalXid {
		return XactCommitted
	}
	return m.clog[xid]
}

// DidCommit is TransactionIdDidCommit.
func (m *XactMgr) DidCommit(xid uint32) bool { return m.Status(xid) == XactCommitted }

// InProgress reports whether xid is still running.
func (m *XactMgr) InProgress(xid uint32) bool { return m.running[xid] }

// Wait blocks until xid is no longer running (XactLockTableWait); the engine
// lock is released while waiting.
func (m *XactMgr) Wait(xid uint32) {
	for m.running[xid] {
		m.done.Wait()
	}
}

// NextXid returns the next xid to be assigned.
func (m *XactMgr) NextXid() uint32 { return m.next }

// Snapshot is an MVCC snapshot (GetSnapshotData) for a backend whose own xid is cur.
type Snapshot struct {
	Xmin, Xmax uint32
	Xip        []uint32
}

// TakeSnapshot builds a snapshot excluding the caller's own xid.
func (m *XactMgr) TakeSnapshot(cur uint32) Snapshot {
	s := Snapshot{Xmin: m.next, Xmax: m.next}
	for x := range m.running {
		if x == cur {
			continue
		}
		s.Xip = append(s.Xip, x)
		if precedes(x, s.Xmin) {
			s.Xmin = x
		}
	}
	if cur != 0 && m.running[cur] && precedes(cur, s.Xmin) {
		s.Xmin = cur
	}
	return s
}

// Card converts the snapshot for the scan_filter datapath.
func (s Snapshot) Card(curXid, curCid uint32) pgcard.Snapshot {
	return pgcard.Snapshot{Xmin: s.Xmin, Xmax: s.Xmax, Xip: s.Xip, CurXid: curXid, CurCid: curCid}
}

func isNormal(x uint32) bool { return x >= FirstNormalXid }

// precedes is TransactionIdPrecedes.
func precedes(a, b uint32) bool {
	if !isNormal(a) || !isNormal(b) {
		return a < b
	}
	return int32(a-b) < 0
}

// XidInSnapshot is XidInMVCCSnapshot without subtransactions.
func (s Snapshot) XidInSnapshot(x uint32) bool {
	if precedes(x, s.Xmin) {
		return false
	}
	if !precedes(x, s.Xmax) {
		return true
	}
	for _, y := range s.Xip {
		if y == x {
			return true
		}
	}
	return false
}
