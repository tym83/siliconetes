package engine

import "github.com/tym83/siliconetes/pkg/pgcard/heap"

// Backend is the visibility context of one statement: the snapshot, the
// backend's own xid and command id, and its combo command ids.
type Backend struct {
	Snap   Snapshot
	Xid    uint32 // 0 until the transaction writes
	Cid    uint32 // snapshot->curcid
	Combos [][2]uint32
}

func (b *Backend) isCurrent(x uint32) bool { return isNormal(x) && x == b.Xid }

// cmin and cmax resolve t_cid through the combo cid map (combocid.c).
func (b *Backend) cmin(t []byte) uint32 {
	c := heap.Cid(t)
	if heap.Infomask(t)&heap.ComboCID != 0 && int(c) < len(b.Combos) {
		return b.Combos[c][0]
	}
	return c
}

func (b *Backend) cmax(t []byte) uint32 {
	c := heap.Cid(t)
	if heap.Infomask(t)&heap.ComboCID != 0 && int(c) < len(b.Combos) {
		return b.Combos[c][1]
	}
	return c
}

// ComboCid returns the combo command id for (cmin, cmax), creating it.
func (b *Backend) ComboCid(cmin, cmax uint32) uint32 {
	for i, p := range b.Combos {
		if p[0] == cmin && p[1] == cmax {
			return uint32(i)
		}
	}
	b.Combos = append(b.Combos, [2]uint32{cmin, cmax})
	return uint32(len(b.Combos) - 1)
}

func lockedOnly(im uint16) bool {
	return im&heap.XmaxLockOnly != 0 || im&(heap.XmaxIsMulti|heap.LockMask) == heap.XmaxExclLock
}

// setHint is SetHintBitsExt: hint bits are only set once the transaction has
// ended (the WAL is flushed synchronously at commit, so no LSN interlock is needed).
func setHint(t []byte, bit uint16) { heap.SetInfomask(t, heap.Infomask(t)|bit) }

// SatisfiesMVCC is HeapTupleSatisfiesMVCC (heapam_visibility.c:939-1096 at
// REL_19_0) without MultiXacts and HEAP_MOVED, which this firmware never creates.
// It runs only for tuples the card returns as RES_SLOW and for DML re-checks.
func (e *Engine) SatisfiesMVCC(t []byte, b *Backend) bool {
	im := heap.Infomask(t)
	xmin, xmax := heap.Xmin(t), heap.Xmax(t)
	if im&heap.XminCommitted == 0 {
		if im&heap.XminFrozen == heap.XminInvalid {
			return false
		}
		if b.isCurrent(xmin) {
			if b.cmin(t) >= b.Cid {
				return false
			}
			if im&heap.XmaxInvalid != 0 || lockedOnly(im) {
				return true
			}
			if !b.isCurrent(xmax) {
				setHint(t, heap.XmaxInvalid)
				return true
			}
			return b.cmax(t) >= b.Cid
		}
		if b.Snap.XidInSnapshot(xmin) {
			return false
		}
		if e.Xacts.DidCommit(xmin) {
			setHint(t, heap.XminCommitted)
		} else {
			setHint(t, heap.XminInvalid)
			return false
		}
	} else if im&heap.XminFrozen != heap.XminFrozen && b.Snap.XidInSnapshot(xmin) {
		return false
	}
	im = heap.Infomask(t)
	if im&heap.XmaxInvalid != 0 || lockedOnly(im) {
		return true
	}
	if im&heap.XmaxCommitted == 0 {
		if b.isCurrent(xmax) {
			return b.cmax(t) >= b.Cid
		}
		if b.Snap.XidInSnapshot(xmax) {
			return true
		}
		if !e.Xacts.DidCommit(xmax) {
			setHint(t, heap.XmaxInvalid)
			return true
		}
		setHint(t, heap.XmaxCommitted)
	} else if b.Snap.XidInSnapshot(xmax) {
		return true
	}
	return false
}
