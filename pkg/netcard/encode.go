package netcard

// bits packs fields into prog_data[79:0], low word first.
type bits [3]uint32

func (b *bits) put(lo, n int, v uint64) {
	for i := 0; i < n; i++ {
		if v>>uint(i)&1 != 0 {
			p := lo + i
			b[p/32] |= 1 << uint(p%32)
		}
	}
}

func b2u(v bool) uint64 {
	if v {
		return 1
	}
	return 0
}

// SvcEntry is one service port: (VIP, port, protocol) plus ClientIP affinity.
type SvcEntry struct {
	Valid       bool
	VIP         uint32
	Port        uint16
	Proto       uint8
	Affinity    bool
	AffinityTmo uint16
}

func (e SvcEntry) Encode() [3]uint32 {
	var b bits
	b.put(0, 1, b2u(e.Valid))
	b.put(1, 32, uint64(e.VIP))
	b.put(33, 16, uint64(e.Port))
	b.put(49, 8, uint64(e.Proto))
	b.put(57, 1, b2u(e.Affinity))
	b.put(58, 16, uint64(e.AffinityTmo))
	return b
}

// EPEntry is one backend of a service port.
type EPEntry struct {
	Ready bool
	IP    uint32
	Port  uint16
}

func (e EPEntry) Encode() [3]uint32 {
	var b bits
	b.put(0, 1, b2u(e.Ready))
	b.put(1, 32, uint64(e.IP))
	b.put(33, 16, uint64(e.Port))
	return b
}

// IdentEntry maps an IP to its security identity and isolation flags.
type IdentEntry struct {
	Valid   bool
	IP      uint32
	ID      uint16
	Ingress bool // selected by a policy with policyTypes Ingress
	Egress  bool // selected by a policy with policyTypes Egress
}

func (e IdentEntry) Encode() [3]uint32 {
	var b bits
	b.put(0, 1, b2u(e.Valid))
	b.put(1, 32, uint64(e.IP))
	b.put(33, 16, uint64(e.ID))
	b.put(49, 1, b2u(e.Ingress))
	b.put(50, 1, b2u(e.Egress))
	return b
}

// RuleEntry is one compiled allow rule.
type RuleEntry struct {
	Valid   bool
	Egress  bool
	Subject uint16
	Peer    uint16 // 0 = any
	Proto   uint8  // 0 = any
	Lo, Hi  uint16
}

func (e RuleEntry) Encode() [3]uint32 {
	var b bits
	b.put(0, 1, b2u(e.Valid))
	b.put(1, 1, b2u(e.Egress))
	b.put(2, 16, uint64(e.Subject))
	b.put(18, 16, uint64(e.Peer))
	b.put(34, 8, uint64(e.Proto))
	b.put(42, 16, uint64(e.Lo))
	b.put(58, 16, uint64(e.Hi))
	return b
}

func maglevEncode(ep int) [3]uint32 { return [3]uint32{uint32(ep), 0, 0} }
