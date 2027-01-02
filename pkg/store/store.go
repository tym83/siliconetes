// Package store is the storage firmware of the Kubernetes computer: it drives the object store
// engine (rtl/ose, Verilated) over its host interface and presents it to kube-apiserver as an
// etcd v3 backend (the kine server bridge speaks the gRPC protocol).
//
// Division of labour, as in the silicon design:
//
//	hardware (RTL): key hashing and lookup, the version chain, the revision counter, the
//	  resourceVersion comparator, the history ring, prefix scans, watch fan-out, compaction;
//	firmware (this package): the value heap allocator in DRAM, sorting and paging of scan
//	  results, delivery of matched events to gRPC streams, lease expiry, the NVM journal.
package store

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/k3s-io/kine/pkg/server"
	"github.com/sirupsen/logrus"
	"github.com/tym83/siliconetes/pkg/chip"
)

const lanes = 256

type lane struct {
	prefix string
	exact  bool
	refs   int
}

type watcher struct {
	id     int64
	prefix string
	exact  bool
	lane   int // -1: slow path (firmware match)
	after  int64
	q      *queue
}

// Store implements server.Backend on top of the chip.
type Store struct {
	mu       sync.Mutex
	ch       *chip.Chip
	heap     *valueHeap
	lanes    [lanes]lane
	watchers map[int64]*watcher
	nextW    int64
	journal  *Journal
	leases   *leaseSweeper
	Metrics  *Metrics

	traceMatch, tracePath string
	traceDone             chan string

	// NoLeaseExpiry leaves keys with a lease in place forever: the machine has no real-time clock,
	// so the lease-expiry comparator has no time source. Set it before Start.
	NoLeaseExpiry bool
}

func New(ch *chip.Chip, j *Journal) *Store {
	s := &Store{ch: ch, heap: newValueHeap(), watchers: map[int64]*watcher{}, journal: j, Metrics: newMetrics()}
	s.leases = newLeaseSweeper(s)
	return s
}

// Start replays the journal (if any) and starts the lease sweeper.
func (s *Store) Start(ctx context.Context) error {
	if s.journal != nil {
		n, err := s.journal.Replay(s)
		if err != nil {
			return err
		}
		logrus.Infof("store: replayed %d journal records, revision %d", n, s.ch.Stats().CurRev)
	}
	// etcd starts at revision 1; kube-apiserver rejects resourceVersion 0 from storage.
	// A fresh machine writes its boot record so the first revision the host sees is 1.
	if s.ch.Stats().CurRev == 0 {
		if _, err := s.Create(ctx, bootKey, []byte("siliconetes"), 0); err != nil {
			return err
		}
	}
	if s.NoLeaseExpiry {
		logrus.Warnf("store: no real-time clock, keys with a lease will not expire")
		return nil
	}
	go s.leases.run(ctx)
	s.leases.rescan()
	return nil
}

// bootKey holds the boot record written on first power-on.
const bootKey = "/siliconetes/boot"

func isPrefix(k string) bool { return strings.HasSuffix(k, "/") }

// cmd runs a chip command with the key or prefix k; the caller holds s.mu.
func (s *Store) cmd(op uint8, k string, rev, vptr uint64, vlen uint32, lease uint64, arg uint32, rev2 uint64) []chip.Resp {
	tracing := s.traceMatch != "" && op != chip.OpGet && strings.Contains(k, s.traceMatch)
	if tracing {
		s.ch.TraceOpen(s.tracePath)
	}
	s.ch.WriteKey([]byte(k))
	r, err := s.ch.Cmd(op, len(k), rev, vptr, vlen, lease, arg, rev2)
	if tracing {
		s.ch.TraceClose()
		s.traceMatch = ""
		s.traceDone <- s.tracePath
	}
	if err != nil {
		logrus.Errorf("chip: %v", err)
		return []chip.Resp{{Status: chip.StBadCmd, Last: 1}}
	}
	s.Metrics.observe(op, s.ch.LastCmdCycles())
	return r
}

func (s *Store) kvFromRec(key string, r chip.Resp, keysOnly bool) *server.KeyValue {
	kv := &server.KeyValue{Key: key, CreateRevision: int64(r.RecCRev), ModRevision: int64(r.RecRev), Lease: int64(r.RecLease)}
	if !keysOnly {
		kv.Value = s.heap.get(r.RecVPtr)
	}
	return kv
}

func (s *Store) kvFromSlot(sl chip.Slot) *server.KeyValue {
	return &server.KeyValue{Key: s.ch.Key(sl.Dir), CreateRevision: int64(sl.CRev), ModRevision: int64(sl.Rev),
		Lease: int64(sl.Lease), Value: s.heap.get(sl.VPtr)}
}

func (s *Store) rev() int64 { return int64(s.ch.Stats().CurRev) }

func (s *Store) checkRev(revision int64) error {
	st := s.ch.Stats()
	if revision > 0 && revision < int64(st.CompactRev) {
		return server.ErrCompacted
	}
	if revision > int64(st.CurRev) {
		return server.ErrFutureRev
	}
	return nil
}

func (s *Store) Get(ctx context.Context, key, rangeEnd string, limit, revision int64, keysOnly bool) (int64, *server.KeyValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkRev(revision); err != nil {
		return s.rev(), nil, err
	}
	r := s.cmd(chip.OpGet, key, uint64(revision), 0, 0, 0, 0, 0)[0]
	rev := int64(r.Rev)
	if revision != 0 {
		rev = revision
	}
	if r.Status != chip.StOK {
		return rev, nil, nil
	}
	return rev, s.kvFromRec(key, r, keysOnly), nil
}

func (s *Store) Create(ctx context.Context, key string, value []byte, lease int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.heap.put(value)
	r := s.cmd(chip.OpCreate, key, 0, p, uint32(len(value)), uint64(lease), 0, 0)[0]
	switch r.Status {
	case chip.StOK:
		s.journal.Append(recCreate, int64(r.Rev), key, value, lease)
		s.dispatch()
		return int64(r.Rev), nil
	case chip.StExists:
		s.heap.release(p)
		return int64(r.Rev), server.ErrKeyExists
	default:
		s.heap.release(p)
		return int64(r.Rev), s.statusErr(r.Status)
	}
}

func (s *Store) Update(ctx context.Context, key string, value []byte, revision, lease int64) (int64, *server.KeyValue, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.heap.put(value)
	r := s.cmd(chip.OpUpdate, key, uint64(revision), p, uint32(len(value)), uint64(lease), 0, 0)[0]
	switch r.Status {
	case chip.StOK:
		s.journal.Append(recUpdate, int64(r.Rev), key, value, lease)
		s.dispatch()
		return int64(r.Rev), s.kvFromRec(key, r, false), true, nil
	case chip.StMismatch:
		s.heap.release(p)
		return int64(r.Rev), s.kvFromRec(key, r, false), false, nil
	case chip.StNotFound:
		s.heap.release(p)
		return int64(r.Rev), nil, false, nil
	default:
		s.heap.release(p)
		return int64(r.Rev), nil, false, s.statusErr(r.Status)
	}
}

func (s *Store) Delete(ctx context.Context, key string, revision int64) (int64, *server.KeyValue, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.cmd(chip.OpDelete, key, uint64(revision), 0, 0, 0, 0, 0)[0]
	switch r.Status {
	case chip.StOK:
		// the tombstone shares the value buffer of the deleted version
		s.heap.retain(r.RecVPtr)
		var prev *server.KeyValue
		if r.RecPrev != chip.NullSlot {
			prev = s.kvFromSlot(s.ch.ReadSlot(r.RecPrev))
		}
		s.journal.Append(recDelete, int64(r.Rev), key, nil, 0)
		s.dispatch()
		return int64(r.Rev), prev, true, nil
	case chip.StNotFound:
		return int64(r.Rev), nil, true, nil
	case chip.StMismatch:
		return int64(r.Rev), s.kvFromRec(key, r, false), false, nil
	default:
		return int64(r.Rev), nil, false, s.statusErr(r.Status)
	}
}

type scanItem struct {
	key string
	r   chip.Resp
}

// scan runs the hardware prefix scan and sorts the result by key (firmware).
func (s *Store) scan(prefix, startKey string, revision int64) []scanItem {
	rs := s.cmd(chip.OpScan, prefix, uint64(revision), 0, 0, 0, 0, 0)
	items := make([]scanItem, 0, len(rs))
	for _, r := range rs {
		if r.Last == 1 {
			break
		}
		k := s.ch.Key(r.Dir)
		if startKey != "" && k <= startKey {
			continue
		}
		items = append(items, scanItem{key: k, r: r})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	return items
}

func (s *Store) List(ctx context.Context, prefix, startKey string, limit, revision int64, keysOnly bool) (int64, []*server.KeyValue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkRev(revision); err != nil {
		return s.rev(), nil, err
	}
	rev := s.rev()
	if revision != 0 {
		rev = revision
	}
	if !isPrefix(prefix) {
		r := s.cmd(chip.OpGet, prefix, uint64(revision), 0, 0, 0, 0, 0)[0]
		if r.Status != chip.StOK {
			return rev, nil, nil
		}
		return rev, []*server.KeyValue{s.kvFromRec(prefix, r, keysOnly)}, nil
	}
	if startKey == prefix {
		startKey = ""
	}
	items := s.scan(prefix, startKey, revision)
	if limit > 0 && int64(len(items)) > limit {
		items = items[:limit]
	}
	kvs := make([]*server.KeyValue, 0, len(items))
	for _, it := range items {
		kvs = append(kvs, s.kvFromRec(it.key, it.r, keysOnly))
	}
	return rev, kvs, nil
}

func (s *Store) Count(ctx context.Context, prefix, startKey string, revision int64) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkRev(revision); err != nil {
		return s.rev(), 0, err
	}
	rev := s.rev()
	if revision != 0 {
		rev = revision
	}
	if startKey == prefix {
		startKey = ""
	}
	return rev, int64(len(s.scan(prefix, startKey, revision))), nil
}

func (s *Store) DbSize(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.ch.Stats()
	return int64(st.SlotsUsed)*64 + int64(st.KeysUsed)*(16+512) + s.heap.bytes, nil
}

func (s *Store) CurrentRevision(ctx context.Context) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev(), nil
}

func (s *Store) Compact(ctx context.Context, revision int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rev := s.compactLocked(revision)
	s.journal.Append(recCompact, revision, "", nil, 0)
	return rev, nil
}

func (s *Store) compactLocked(revision int64) int64 {
	st := s.ch.Stats()
	if revision <= int64(st.CompactRev) {
		return int64(st.CurRev)
	}
	rs := s.cmd(chip.OpCompact, "", uint64(revision), 0, 0, 0, 0, 0)
	freed := 0
	for _, r := range rs {
		if r.Last == 1 {
			break
		}
		s.heap.release(r.RecVPtr)
		freed++
	}
	logrus.Infof("store: compacted to %d, freed %d versions", revision, freed)
	return int64(rs[len(rs)-1].Rev)
}

func (s *Store) statusErr(st uint8) error {
	switch st {
	case chip.StFull, chip.StRingFull:
		return server.ErrGRPCUnhealthy
	case chip.StCompacted:
		return server.ErrCompacted
	}
	return server.ErrGRPCUnhealthy
}

// Watch programs a hardware watch lane for the prefix (shared by identical prefixes), replays
// history from the chip's revision ring and then streams live events from the commit stream.
func (s *Store) Watch(ctx context.Context, key string, revision int64) server.WatchResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.rev()
	st := s.ch.Stats()
	q := newQueue()
	errc := make(chan error, 1)
	if revision > 0 && revision <= int64(st.CompactRev) {
		close(q.out)
		return server.WatchResult{CurrentRevision: cur, CompactRevision: int64(st.CompactRev), Events: q.out, Errorc: errc}
	}
	exact := !isPrefix(key)
	w := &watcher{id: s.nextW, prefix: key, exact: exact, lane: s.acquireLane(key, exact), after: cur, q: q}
	s.nextW++
	if revision > 0 && revision <= cur {
		arg := uint32(0)
		if exact {
			arg = 2
		}
		rs := s.cmd(chip.OpHist, key, uint64(revision), 0, 0, 0, arg, uint64(cur))
		var evs []*server.Event
		for _, r := range rs {
			if r.Last == 1 {
				break
			}
			evs = append(evs, s.eventFromSlot(s.ch.ReadSlot(r.Slot)))
		}
		if len(evs) > 0 {
			q.push(evs)
		}
	}
	s.watchers[w.id] = w
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		delete(s.watchers, w.id)
		s.releaseLane(w.lane)
		s.mu.Unlock()
		q.close()
	}()
	return server.WatchResult{CurrentRevision: cur, Events: q.out, Errorc: errc}
}

func (s *Store) acquireLane(prefix string, exact bool) int {
	free := -1
	for i := range s.lanes {
		l := &s.lanes[i]
		if l.refs > 0 && l.prefix == prefix && l.exact == exact {
			l.refs++
			return i
		}
		if l.refs == 0 && free < 0 {
			free = i
		}
	}
	if free < 0 {
		s.Metrics.slowPath.Add(1)
		return -1
	}
	s.lanes[free] = lane{prefix: prefix, exact: exact, refs: 1}
	flags := uint64(1)
	if exact {
		flags |= 2
	}
	s.cmd(chip.OpSub, prefix, flags, 0, 0, 0, uint32(free), 0)
	return free
}

func (s *Store) releaseLane(i int) {
	if i < 0 {
		return
	}
	s.lanes[i].refs--
	if s.lanes[i].refs == 0 {
		s.cmd(chip.OpSub, "", 0, 0, 0, 0, uint32(i), 0)
		s.lanes[i] = lane{}
	}
}

func (s *Store) eventFromSlot(sl chip.Slot) *server.Event {
	kv := s.kvFromSlot(sl)
	ev := &server.Event{KV: kv, Create: sl.Flags&chip.FlagCreate != 0, Delete: sl.Flags&chip.FlagTombstone != 0}
	if sl.Prev != chip.NullSlot && !ev.Create {
		ev.PrevKV = s.kvFromSlot(s.ch.ReadSlot(sl.Prev))
	}
	return ev
}

// dispatch delivers the commit stream to watchers; the caller holds s.mu.
func (s *Store) dispatch() {
	for _, e := range s.ch.Events() {
		var ev *server.Event
		for _, w := range s.watchers {
			if int64(e.Rev) <= w.after {
				continue
			}
			hit := false
			if w.lane >= 0 {
				hit = e.Match[w.lane/64]&(1<<(uint(w.lane)%64)) != 0
			} else {
				if ev == nil {
					ev = s.eventFromSlot(s.ch.ReadSlot(e.Slot))
				}
				hit = (w.exact && ev.KV.Key == w.prefix) || (!w.exact && strings.HasPrefix(ev.KV.Key, w.prefix))
			}
			if !hit {
				continue
			}
			if ev == nil {
				ev = s.eventFromSlot(s.ch.ReadSlot(e.Slot))
			}
			w.q.push([]*server.Event{ev})
		}
		if ev == nil {
			ev = s.eventFromSlot(s.ch.ReadSlot(e.Slot))
		}
		s.leases.observe(ev)
	}
}

// queue is an unbounded, ordered event queue feeding one watch stream.
type queue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	items  [][]*server.Event
	closed bool
	out    chan []*server.Event
}

func newQueue() *queue {
	q := &queue{out: make(chan []*server.Event, 100)}
	q.cond = sync.NewCond(&q.mu)
	go q.pump()
	return q
}

func (q *queue) push(evs []*server.Event) {
	q.mu.Lock()
	q.items = append(q.items, evs)
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *queue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.cond.Signal()
}

func (q *queue) pump() {
	for {
		q.mu.Lock()
		for len(q.items) == 0 && !q.closed {
			q.cond.Wait()
		}
		if len(q.items) == 0 && q.closed {
			q.mu.Unlock()
			close(q.out)
			return
		}
		batch := q.items[0]
		for len(q.items) > 1 && len(batch) < 100 {
			q.items = q.items[1:]
			batch = append(batch, q.items[0]...)
		}
		q.items = q.items[1:]
		q.mu.Unlock()
		q.out <- batch
	}
}

var _ server.Backend = (*Store)(nil)

// unused guard for time import in builds without leases
var _ = time.Second

// TraceNext arms a VCD trace of the next write command whose key contains match; the returned
// channel receives the trace path once that command has finished.
func (s *Store) TraceNext(match, path string) <-chan string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.traceMatch, s.tracePath = match, path
	s.traceDone = make(chan string, 1)
	return s.traceDone
}

// Snapshot writes a consistent copy of the NVM journal (an A/B bank image) and returns its revision.
func (s *Store) Snapshot(dst string) (int64, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.journal.Snapshot(dst)
	return s.rev(), n, err
}
