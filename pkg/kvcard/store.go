package kvcard

import (
	"errors"
	"math"
	"strconv"
	"sync"
	"time"
)

// Store is the functional model of the card firmware: it owns the key heap
// free lists and the value memory, turns keyspace operations into probe engine
// commands and frees what the completions hand back. Every key lookup goes
// through the Verilated kv_probe; the index, the key bytes, integer values and
// expiry times live in the card's SRAMs, string values in card DRAM (here a Go
// slice indexed by value handle).
type Store struct {
	mu   sync.Mutex
	card *Card
	Now  func() int64 // card clock in ms

	bump  uint32              // next never-used key heap word
	free  map[uint32][]uint32 // free key heap blocks by size in words
	vals  [][]byte            // value handle h is vals[h-1]
	vfree []uint64

	// LastCycles and LastProbes describe the last engine command.
	LastCycles uint64
	LastProbes uint32
	// Rehashes counts table rebuilds that cleared tombstones.
	Rehashes uint64
	// MaxLoad is the share of slots (live plus tombstones) above which a
	// rebuild runs before the next write.
	MaxLoad float64
}

// Errors of keyspace operations; the RESP server maps them to Valkey replies.
var (
	ErrNotInt   = errors.New("value is not an integer or out of range")
	ErrOverflow = errors.New("increment or decrement would overflow")
	ErrOOM      = errors.New("command not allowed when used memory > 'maxmemory'")
	ErrKeyLong  = errors.New("key is longer than the card key buffer (4096 bytes)")
)

// NewStore powers on a firmware model over card.
func NewStore(card *Card) *Store {
	return &Store{card: card, Now: func() int64 { return time.Now().UnixMilli() }, free: map[uint32][]uint32{},
		MaxLoad: 0.75}
}

// Card returns the card under the store.
func (s *Store) Card() *Card { return s.card }

func nwords(n uint32) uint32 { return (n + 7) / 8 }

func (s *Store) alloc(nw uint32) (uint32, bool) {
	if nw == 0 {
		return 0, true
	}
	if l := s.free[nw]; len(l) > 0 {
		p := l[len(l)-1]
		s.free[nw] = l[:len(l)-1]
		return p, true
	}
	if s.bump+nw > HeapWords {
		return 0, false
	}
	p := s.bump
	s.bump += nw
	return p, true
}

func (s *Store) release(p, nw uint32) {
	if nw > 0 {
		s.free[nw] = append(s.free[nw], p)
	}
}

func (s *Store) putVal(b []byte) uint64 {
	c := append([]byte(nil), b...)
	if n := len(s.vfree); n > 0 {
		h := s.vfree[n-1]
		s.vfree = s.vfree[:n-1]
		s.vals[h-1] = c
		return h
	}
	s.vals = append(s.vals, c)
	return uint64(len(s.vals))
}

func (s *Store) getVal(h uint64) []byte { return s.vals[h-1] }

func (s *Store) dropVal(isInt bool, h uint64) {
	if !isInt && h != 0 {
		s.vals[h-1] = nil
		s.vfree = append(s.vfree, h)
	}
}

// dropEntry frees the key space and value of an entry that left the table.
func (s *Store) dropEntry(c Completion) {
	s.release(c.KPtr, nwords(c.KLen))
	s.dropVal(c.IsInt, c.Val)
}

func (s *Store) exec(cmd Cmd, key []byte) ([]Completion, error) {
	if len(key) > MaxKey {
		return nil, ErrKeyLong
	}
	cmd.Now = uint64(s.Now())
	rs, cyc := s.card.Exec(cmd, key)
	s.LastCycles = cyc
	if len(rs) > 0 {
		s.LastProbes = rs[0].Probes
	}
	if cmd.Op <= OpExpire && len(rs) == 1 && rs[0].Status == StTooLong {
		return nil, ErrKeyLong
	}
	return rs, nil
}

// String2ll reports whether b is an integer the way Valkey's string2ll
// accepts it (src/util.c, 9.2.2): no sign but '-', no leading zeros, no
// spaces, at most 20 bytes, within int64.
func String2ll(b []byte) (int64, bool) {
	n := len(b)
	if n == 0 || n >= 21 {
		return 0, false
	}
	if n == 1 && b[0] >= '0' && b[0] <= '9' {
		return int64(b[0] - '0'), true
	}
	p := 0
	neg := false
	if b[0] == '-' {
		neg = true
		p++
		if p == n {
			return 0, false
		}
	}
	if b[p] < '1' || b[p] > '9' {
		return 0, false
	}
	var v uint64 = uint64(b[p] - '0')
	p++
	for ; p < n; p++ {
		if b[p] < '0' || b[p] > '9' {
			return 0, false
		}
		d := uint64(b[p] - '0')
		if v > math.MaxUint64/10 || v*10 > math.MaxUint64-d {
			return 0, false
		}
		v = v*10 + d
	}
	if neg {
		if v > uint64(math.MaxInt64)+1 {
			return 0, false
		}
		return -int64(v-1) - 1, true
	}
	if v > math.MaxInt64 {
		return 0, false
	}
	return int64(v), true
}

func (s *Store) value(c Completion) []byte {
	if c.IsInt {
		return []byte(strconv.FormatInt(int64(c.Val), 10))
	}
	return s.getVal(c.Val)
}

// Get returns the value of key.
func (s *Store) Get(key []byte) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.exec(Cmd{Op: OpGet}, key)
	if err != nil {
		return nil, false, err
	}
	c := rs[0]
	switch c.Status {
	case StHit:
		return s.value(c), true, nil
	case StExpired:
		s.dropEntry(c)
	}
	return nil, false, nil
}

// SetOpts are the options of SET.
type SetOpts struct {
	NX, XX, KeepTTL bool
	ExpAt           int64 // absolute expiry in ms, 0 = none
}

// Set stores val under key. It reports whether the value was written and the
// previous value (for SET ... GET).
func (s *Store) Set(key, val []byte, o SetOpts) (written bool, old []byte, hadOld bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.maybeRehash(); err != nil {
		return false, nil, false, err
	}
	cmd := Cmd{Op: OpSet, Exp: uint64(o.ExpAt)}
	if o.NX {
		cmd.Flags |= FlagNX
	}
	if o.XX {
		cmd.Flags |= FlagXX
	}
	if o.KeepTTL {
		cmd.Flags |= FlagKeepTTL
	}
	if v, ok := String2ll(val); ok {
		cmd.IsInt, cmd.Val = true, uint64(v)
	}
	nw := nwords(uint32(len(key)))
	var ok bool
	if !o.XX {
		if cmd.KPtr, ok = s.alloc(nw); !ok {
			return false, nil, false, ErrOOM
		}
	}
	var h uint64
	if !cmd.IsInt {
		h = s.putVal(val)
		cmd.Val = h
	}
	rs, err := s.exec(cmd, key)
	if err != nil {
		if !o.XX {
			s.release(cmd.KPtr, nw)
		}
		s.dropVal(cmd.IsInt, h)
		return false, nil, false, err
	}
	c := rs[0]
	if !o.XX && !c.NewKey {
		s.release(cmd.KPtr, nw)
	}
	present := c.Found && !c.Expired
	if present {
		old, hadOld = append([]byte(nil), s.value(c)...), true
	}
	switch c.Status {
	case StInserted:
		if c.Found { // replaced an expired entry in place
			s.dropVal(c.IsInt, c.Val)
		}
		return true, old, hadOld, nil
	case StUpdated:
		s.dropVal(c.IsInt, c.Val)
		return true, old, hadOld, nil
	case StNop:
		if c.Found && c.Expired { // XX on an expired key: the engine removed it
			s.dropEntry(c)
		}
		s.dropVal(cmd.IsInt, h)
		return false, old, hadOld, nil
	case StFull:
		s.dropVal(cmd.IsInt, h)
		return false, nil, false, ErrOOM
	}
	s.dropVal(cmd.IsInt, h)
	return false, nil, false, errors.New("unexpected card status " + StatusNames[c.Status])
}

// Del deletes key and reports whether it existed.
func (s *Store) Del(key []byte) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.exec(Cmd{Op: OpDel}, key)
	if err != nil {
		return false, err
	}
	c := rs[0]
	if c.Status == StHit || c.Status == StExpired {
		s.dropEntry(c)
	}
	return c.Status == StHit, nil
}

// Exists reports whether key exists.
func (s *Store) Exists(key []byte) (bool, error) {
	_, ok, err := s.Get(key)
	return ok, err
}

// IncrBy adds d to the integer value of key (absent keys start at 0).
func (s *Store) IncrBy(key []byte, d int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.maybeRehash(); err != nil {
		return 0, err
	}
	nw := nwords(uint32(len(key)))
	kp, ok := s.alloc(nw)
	if !ok {
		return 0, ErrOOM
	}
	rs, err := s.exec(Cmd{Op: OpIncr, Val: uint64(d), KPtr: kp}, key)
	if err != nil {
		s.release(kp, nw)
		return 0, err
	}
	c := rs[0]
	if !c.NewKey {
		s.release(kp, nw)
	}
	switch c.Status {
	case StUpdated:
		return int64(c.Val), nil
	case StInserted:
		if c.Found {
			s.dropVal(c.IsInt, c.Val)
		}
		return d, nil
	case StNotInt:
		return 0, ErrNotInt
	case StOverflow:
		return 0, ErrOverflow
	case StFull:
		return 0, ErrOOM
	}
	return 0, errors.New("unexpected card status " + StatusNames[c.Status])
}

// ExpireAt sets the absolute expiry of key in ms; a time not in the future
// deletes the key, as EXPIRE with a past time does in Valkey. at = 0 removes
// the expiry (PERSIST). It reports whether the key existed and, for PERSIST,
// whether it had an expiry.
func (s *Store) ExpireAt(key []byte, at int64) (existed bool, hadTTL bool, err error) {
	if at != 0 && at <= s.Now() {
		ok, err := s.Del(key)
		return ok, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.exec(Cmd{Op: OpExpire, Exp: uint64(at)}, key)
	if err != nil {
		return false, false, err
	}
	c := rs[0]
	if c.Status == StExpired {
		s.dropEntry(c)
	}
	return c.Status == StHit, c.Status == StHit && c.Exp != 0, nil
}

// PTTL returns the remaining time to live of key in ms, -1 without expiry,
// -2 when the key does not exist.
func (s *Store) PTTL(key []byte) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rs, err := s.exec(Cmd{Op: OpGet}, key)
	if err != nil {
		return 0, err
	}
	c := rs[0]
	switch c.Status {
	case StHit:
		if c.Exp == 0 {
			return -1, nil
		}
		t := int64(c.Exp) - s.Now()
		if t < 0 {
			t = 0
		}
		return t, nil
	case StExpired:
		s.dropEntry(c)
	}
	return -2, nil
}

// ScanEntry is a live key found by Scan.
type ScanEntry struct {
	Key  []byte
	Comp Completion
}

// Scan walks count slots from cursor on the engine, reaping expired keys, and
// returns the live keys and the next cursor (0 when the walk is complete).
func (s *Store) Scan(cursor uint32, count int) (uint32, []ScanEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scanLocked(cursor, count)
}

func (s *Store) scanLocked(cursor uint32, count int) (uint32, []ScanEntry, error) {
	if count < 1 {
		count = 1
	}
	if count > Slots {
		count = Slots
	}
	if cursor >= Slots {
		return 0, nil, nil
	}
	rs, err := s.exec(Cmd{Op: OpScan, Cursor: cursor, Count: uint32(count)}, nil)
	if err != nil {
		return 0, nil, err
	}
	var out []ScanEntry
	var next uint32
	for _, c := range rs {
		switch c.Status {
		case StEntry:
			k, cyc := s.card.ReadKey(c.KPtr, c.KLen)
			s.LastCycles += cyc
			out = append(out, ScanEntry{Key: k, Comp: c})
		case StExpired:
			s.dropEntry(c)
		case StEnd:
			next = c.Slot
		}
	}
	return next, out, nil
}

// Keys returns every live key (a full walk of the slot table).
func (s *Store) Keys() ([][]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, es, err := s.scanLocked(0, Slots)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(es))
	for i, e := range es {
		out[i] = e.Key
	}
	return out, nil
}

// DBSize returns the number of keys in the table. Like Valkey's DBSIZE it
// counts keys that have expired but were not reaped yet.
func (s *Store) DBSize() int {
	return int(s.card.Stats().Live)
}

// Flush empties the keyspace.
func (s *Store) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
}

func (s *Store) flushLocked() {
	s.exec(Cmd{Op: OpFlush}, nil)
	s.bump = 0
	s.free = map[uint32][]uint32{}
	s.vals = nil
	s.vfree = nil
}

// maybeRehash rebuilds the table when live keys plus tombstones fill more
// than MaxLoad of the slots and at least a quarter of that are tombstones:
// the firmware walks the table with SCAN, flushes it and reinserts every live
// entry with SET, so probe chains lose their tombstones. Key bytes stay where
// they are in the key heap.
func (s *Store) maybeRehash() error {
	st := s.card.Stats()
	used := float64(st.Live + st.Tombs)
	if used < s.MaxLoad*Slots {
		return nil
	}
	if float64(st.Tombs) < used/4 {
		if float64(st.Live) >= s.MaxLoad*Slots {
			return ErrOOM
		}
		return nil
	}
	_, es, err := s.scanLocked(0, Slots)
	if err != nil {
		return err
	}
	s.exec(Cmd{Op: OpFlush}, nil)
	for _, e := range es {
		c := e.Comp
		rs, err := s.exec(Cmd{Op: OpSet, IsInt: c.IsInt, Val: c.Val, Exp: c.Exp, KPtr: c.KPtr}, e.Key)
		if err != nil {
			return err
		}
		if rs[0].Status != StInserted {
			return errors.New("rehash: card status " + StatusNames[rs[0].Status])
		}
	}
	s.Rehashes++
	return nil
}

// KeySlot returns the Redis Cluster hash slot of key, computed on crc16_slot.
func (s *Store) KeySlot(key []byte) (uint16, uint64) {
	slot, _, _, cyc := s.card.KeySlot(key)
	return slot, cyc
}
