package store

// valueHeap models the value region of the machine's DRAM: the engine stores only pointers and
// lengths, the value bytes are written by DMA. Buffers are reference counted because a
// tombstone shares the buffer of the version it deletes.
type valueHeap struct {
	next  uint64
	bufs  map[uint64]*vbuf
	bytes int64
}

type vbuf struct {
	data []byte
	refs int
}

func newValueHeap() *valueHeap { return &valueHeap{next: 1 << 12, bufs: map[uint64]*vbuf{}} }

func (h *valueHeap) put(b []byte) uint64 {
	p := h.next
	h.next += uint64(len(b)+63) &^ 63
	if len(b) == 0 {
		h.next += 64
	}
	c := make([]byte, len(b))
	copy(c, b)
	h.bufs[p] = &vbuf{data: c, refs: 1}
	h.bytes += int64(len(b))
	return p
}

func (h *valueHeap) get(p uint64) []byte {
	if v, ok := h.bufs[p]; ok {
		return v.data
	}
	return nil
}

func (h *valueHeap) retain(p uint64) {
	if v, ok := h.bufs[p]; ok {
		v.refs++
	}
}

func (h *valueHeap) release(p uint64) {
	v, ok := h.bufs[p]
	if !ok {
		return
	}
	v.refs--
	if v.refs <= 0 {
		h.bytes -= int64(len(v.data))
		delete(h.bufs, p)
	}
}
