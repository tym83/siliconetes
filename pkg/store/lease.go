package store

import (
	"container/heap"
	"context"
	"sync"
	"time"

	"github.com/k3s-io/kine/pkg/server"
	"github.com/tym83/siliconetes/pkg/chip"
)

// leaseSweeper expires keys written with a lease (TTL in seconds, the kine convention).
// In silicon this is the RTC lease-expiry comparator (rtl/rtc); here it runs in firmware.
type leaseSweeper struct {
	s    *Store
	mu   sync.Mutex
	pq   expiryHeap
	wake chan struct{}
}

type expiry struct {
	at     time.Time
	key    string
	modRev int64
}

type expiryHeap []expiry

func (h expiryHeap) Len() int            { return len(h) }
func (h expiryHeap) Less(i, j int) bool  { return h[i].at.Before(h[j].at) }
func (h expiryHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *expiryHeap) Push(x interface{}) { *h = append(*h, x.(expiry)) }
func (h *expiryHeap) Pop() interface{} {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

func newLeaseSweeper(s *Store) *leaseSweeper {
	return &leaseSweeper{s: s, wake: make(chan struct{}, 1)}
}

// observe is called with s.mu held for every committed change.
func (l *leaseSweeper) observe(ev *server.Event) {
	if ev.Delete || ev.KV.Lease <= 0 {
		return
	}
	l.mu.Lock()
	heap.Push(&l.pq, expiry{at: time.Now().Add(time.Duration(ev.KV.Lease) * time.Second), key: ev.KV.Key, modRev: ev.KV.ModRevision})
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// rescan schedules every live leased key (after a journal replay).
func (l *leaseSweeper) rescan() {
	l.s.mu.Lock()
	items := l.s.scan("/", "", 0)
	for _, it := range items {
		if it.r.RecLease > 0 {
			l.observe(&server.Event{KV: &server.KeyValue{Key: it.key, Lease: int64(it.r.RecLease), ModRevision: int64(it.r.RecRev)}})
		}
	}
	l.s.mu.Unlock()
}

func (l *leaseSweeper) run(ctx context.Context) {
	for {
		l.mu.Lock()
		var wait time.Duration = time.Hour
		var due []expiry
		now := time.Now()
		for l.pq.Len() > 0 && !l.pq[0].at.After(now) {
			due = append(due, heap.Pop(&l.pq).(expiry))
		}
		if l.pq.Len() > 0 {
			wait = time.Until(l.pq[0].at)
		}
		l.mu.Unlock()
		for _, e := range due {
			// delete only if the key still has the version that carried this lease
			l.s.mu.Lock()
			r := l.s.cmd(chip.OpDelete, e.key, uint64(e.modRev), 0, 0, 0, 0, 0)[0]
			if r.Status == chip.StOK {
				l.s.heap.retain(r.RecVPtr)
				l.s.journal.Append(recDelete, int64(r.Rev), e.key, nil, 0)
				l.s.dispatch()
			}
			l.s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-l.wake:
		case <-time.After(wait):
		}
	}
}
