package engine

import (
	"fmt"

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// ScanStats are the card counters of one sequential scan.
type ScanStats struct {
	Pages        int
	Tuples       int    // LP_NORMAL tuples examined by scan_filter
	Matches      int    // K_MATCH outputs
	ClogLookups  int    // K_CLOG outputs resolved by the firmware (hint bits set, tuple resubmitted)
	Slow         int    // K_SLOW outputs decided by the firmware
	PredChecks   int    // K_PRED outputs (NULLs or short tuples)
	DMACycles    uint64 // page buffer fill
	FilterCycles uint64 // scan_filter start to done, including resubmits
	Terms        int    // predicate terms offloaded to the card
}

// String formats the stats for a NOTICE.
func (s ScanStats) String() string {
	return fmt.Sprintf("card scan: pages=%d tuples=%d terms=%d match=%d clog=%d slow=%d recheck=%d cycles: dma=%d filter=%d",
		s.Pages, s.Tuples, s.Terms, s.Matches, s.ClogLookups, s.Slow, s.PredChecks, s.DMACycles, s.FilterCycles)
}

// Add accumulates another scan's counters.
func (s *ScanStats) Add(o ScanStats) {
	s.Pages += o.Pages
	s.Tuples += o.Tuples
	s.Matches += o.Matches
	s.ClogLookups += o.ClogLookups
	s.Slow += o.Slow
	s.PredChecks += o.PredChecks
	s.DMACycles += o.DMACycles
	s.FilterCycles += o.FilterCycles
	if o.Terms > s.Terms {
		s.Terms = o.Terms
	}
}

// ScanFunc receives a visible tuple. offloaded is true when the card has
// already checked the offloaded predicate terms on it.
type ScanFunc func(tid TID, tup []byte, offloaded bool) error

// SeqScan streams every page of r through the card: DMA into the page buffer,
// scan_filter with the snapshot and up to pgcard.NTerm offloaded terms, then
// the firmware finishes the outputs that need it. Visible tuples are passed to
// fn in page order.
func (e *Engine) SeqScan(r *Relation, b *Backend, terms []pgcard.Term, fn ScanFunc) (ScanStats, error) {
	st := ScanStats{Terms: len(terms)}
	snap := b.Snap.Card(b.Xid, b.Cid)
	for blk, page := range r.Pages {
		if err := e.scanPage(r, blk, page, snap, b, terms, &st, fn); err != nil {
			return st, err
		}
	}
	return st, nil
}

// scanPage loads one page and finishes its outputs while holding the page buffer.
func (e *Engine) scanPage(r *Relation, blk int, page []byte, snap pgcard.Snapshot, b *Backend,
	terms []pgcard.Term, st *ScanStats, fn ScanFunc) error {
	e.Card.Acquire()
	type hit struct {
		tid       TID
		offloaded bool
	}
	var hits []hit
	collect := func(tid TID, _ []byte, off bool) error {
		hits = append(hits, hit{tid, off})
		return nil
	}
	err := func() error {
		defer e.Card.Release()
		dma, err := e.Card.LoadPage(page)
		if err != nil {
			return err
		}
		st.Pages++
		st.DMACycles += dma
		res, err := e.Card.Scan(snap, terms, 1, 0xFFFF)
		if err != nil {
			return err
		}
		st.Tuples += int(res.Tuples)
		st.FilterCycles += res.Cycles
		for _, o := range res.Outs {
			if err := e.finish(r, blk, page, o, snap, b, terms, st, collect); err != nil {
				return err
			}
		}
		return nil
	}()
	if err != nil {
		return err
	}
	// the callback runs after the page buffer is released
	for _, h := range hits {
		if err := fn(h.tid, heap.Tuple(page, int(h.tid.Off)), h.offloaded); err != nil {
			return err
		}
	}
	return nil
}

// finish handles one scan_filter output.
func (e *Engine) finish(r *Relation, blk int, page []byte, o pgcard.Out, snap pgcard.Snapshot,
	b *Backend, terms []pgcard.Term, st *ScanStats, fn ScanFunc) error {
	tid := TID{uint32(blk), o.Off}
	for round := 0; round < 3; round++ {
		tup := heap.Tuple(page, int(o.Off))
		switch o.Kind {
		case pgcard.KindMatch:
			st.Matches++
			return fn(tid, tup, true)
		case pgcard.KindPred:
			st.PredChecks++
			return fn(tid, tup, false)
		case pgcard.KindSlow:
			st.Slow++
			if e.SatisfiesMVCC(tup, b) {
				return fn(tid, tup, false)
			}
			return nil
		case pgcard.KindClog:
			// TransactionIdDidCommit, then SetHintBitsExt and write the
			// infomask word back into the page buffer before resubmitting.
			st.ClogLookups++
			committed := e.Xacts.DidCommit(o.Xid)
			var bit uint16
			switch {
			case o.Res == pgcard.ResClogXmin && committed:
				bit = heap.XminCommitted
			case o.Res == pgcard.ResClogXmin:
				bit = heap.XminInvalid
			case committed:
				bit = heap.XmaxCommitted
			default:
				bit = heap.XmaxInvalid
			}
			setHint(tup, bit)
			lpOff, _, _ := heap.ItemID(page, int(o.Off))
			w := lpOff/8 + 2
			e.Card.WriteWord(uint32(w), le64(page[8*w:]))
			res, err := e.Card.Scan(snap, terms, o.Off, o.Off)
			if err != nil {
				return err
			}
			st.FilterCycles += res.Cycles
			if len(res.Outs) == 0 {
				return nil // invisible or the predicate failed
			}
			o = res.Outs[0]
		}
	}
	return fmt.Errorf("pgcard: visibility did not converge for tuple (%d,%d)", blk, o.Off)
}

func le64(b []byte) uint64 {
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}
