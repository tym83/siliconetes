package engine

import (
	"bytes"
	"math/rand"
	"os"
	"testing"

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/pgcard/heap"
)

// TestScanMatchesSoftware runs a random transactional workload and checks that
// every sequential scan through the Verilated scan_filter returns exactly the
// tuples that the software HeapTupleSatisfiesMVCC plus predicate would return.
func TestScanMatchesSoftware(t *testing.T) {
	card := pgcard.New()
	defer card.Close()
	dir := t.TempDir()
	e, err := New(card, dir)
	if err != nil {
		t.Fatal(err)
	}
	rel := &Relation{Oid: e.NewOid(), Name: "t", Cols: []heap.Column{
		{Name: "id", Type: heap.Int4OID}, {Name: "v", Type: heap.Int8OID}, {Name: "s", Type: heap.TextOID}}}
	rng := rand.New(rand.NewSource(1))
	type live struct {
		xid  uint32
		cid  uint32
		back *Backend
	}
	var open []*live
	var tids []TID
	var total ScanStats
	for step := 0; step < 3000; step++ {
		switch op := rng.Intn(10); {
		case op < 2 || len(open) == 0:
			x := e.Xacts.Assign()
			open = append(open, &live{xid: x, back: &Backend{Xid: x}})
		case op < 5:
			l := open[rng.Intn(len(open))]
			vals := []heap.Datum{{I: int64(rng.Intn(100))}, {I: rng.Int63n(1 << 40)}, {S: "x"}}
			if rng.Intn(10) == 0 {
				vals[1] = heap.Datum{Null: true}
			}
			tid, err := e.Insert(rel, vals, l.xid, l.cid, 0)
			if err != nil {
				t.Fatal(err)
			}
			tids = append(tids, tid)
			l.cid++
		case op < 6 && len(tids) > 0:
			l := open[rng.Intn(len(open))]
			tid := tids[rng.Intn(len(tids))]
			tp := rel.tuple(tid)
			im := heap.Infomask(tp)
			xm := heap.Xmax(tp)
			if im&heap.XmaxInvalid != 0 || (xm != l.xid && e.Xacts.Status(xm) == XactAborted) {
				l.back.Cid = l.cid
				e.MarkDeleted(rel, tid, l.back, nil)
				l.cid++
			}
		case op < 8:
			i := rng.Intn(len(open))
			l := open[i]
			e.EndXact(l.xid, rng.Intn(4) != 0)
			open = append(open[:i], open[i+1:]...)
		default:
			var b *Backend
			if len(open) > 0 && rng.Intn(2) == 0 {
				l := open[rng.Intn(len(open))]
				b = &Backend{Xid: l.xid, Cid: l.cid, Combos: l.back.Combos, Snap: e.Xacts.TakeSnapshot(l.xid)}
			} else {
				b = &Backend{Snap: e.Xacts.TakeSnapshot(0)}
			}
			lo := int64(rng.Intn(100))
			terms := []pgcard.Term{{Off: 0, Op: pgcard.OpGE, Val: lo}, {Off: 8, Int8: true, Op: pgcard.OpLT, Val: 1 << 39}}
			// software expectation on a copy of the pages (hint bits must not leak)
			want := map[TID]bool{}
			for blk, p := range rel.Pages {
				cp := bytes.Clone(p)
				for off := 1; off <= heap.NumItems(cp); off++ {
					tp := heap.Tuple(cp, off)
					if !e.SatisfiesMVCC(tp, b) {
						continue
					}
					d, _ := heap.Deform(rel.Cols, tp)
					if d[0].I >= lo && !d[1].Null && d[1].I < 1<<39 {
						want[TID{uint32(blk), uint16(off)}] = true
					}
				}
			}
			got := map[TID]bool{}
			st, err := e.SeqScan(rel, b, terms, func(tid TID, tp []byte, off bool) error {
				d, _ := heap.Deform(rel.Cols, tp)
				if off || (d[0].I >= lo && !d[1].Null && d[1].I < 1<<39) {
					got[tid] = true
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			total.Add(st)
			if len(got) != len(want) {
				t.Fatalf("step %d: card returned %d tuples, software %d", step, len(got), len(want))
			}
			for k := range want {
				if !got[k] {
					t.Fatalf("step %d: tuple %v missing from the card scan", step, k)
				}
			}
		}
	}
	t.Logf("pages=%d(last) scans total: %s", len(rel.Pages), total)
	f, _ := os.Open(dir + "/pg_wal/000000010000000000000001")
	n, bad, err := VerifyWAL(f)
	if err != nil || bad != 0 || n == 0 {
		t.Fatalf("WAL verify: records=%d bad=%d err=%v", n, bad, err)
	}
	t.Logf("WAL: %d records, all xl_crc values from the card crc32c match hash/crc32 Castagnoli", n)
}
