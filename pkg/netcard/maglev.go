package netcard

import (
	"crypto/sha256"
	"encoding/binary"
	"hash/crc32"
)

// maglevPerm is the preference list of one backend: offset + j*skip (mod m), skip odd so it is
// coprime with the power-of-two m and the list visits every slot (sim/netcard/netcard_ref.py).
func maglevPerm(name string, m int) []int {
	h := sha256.Sum256([]byte(name))
	off := int(binary.BigEndian.Uint32(h[0:4]) % uint32(m))
	skip := int(binary.BigEndian.Uint32(h[4:8])%uint32(m/2))*2 + 1
	p := make([]int, m)
	for j := range p {
		p[j] = (off + j*skip) % m
	}
	return p
}

// MaglevBuild fills an m-slot table with backend names by classic Maglev population.
func MaglevBuild(names []string, m int) []string {
	t := make([]string, m)
	if len(names) == 0 {
		return t
	}
	perms := make([][]int, len(names))
	next := make([]int, len(names))
	for i, n := range names {
		perms[i] = maglevPerm(n, m)
	}
	for filled := 0; filled < m; {
		for i := range names {
			for t[perms[i][next[i]]] != "" {
				next[i]++
			}
			t[perms[i][next[i]]] = names[i]
			next[i]++
			filled++
			if filled == m {
				break
			}
		}
	}
	return t
}

// MaglevRemove refills only the slots of backends that are no longer in alive, round robin over
// the survivors in their preference order, so flows of the survivors do not move.
func MaglevRemove(prev []string, alive []string) []string {
	m := len(prev)
	keep := map[string]bool{}
	for _, a := range alive {
		keep[a] = true
	}
	t := make([]string, m)
	free := 0
	for s, n := range prev {
		if keep[n] {
			t[s] = n
		} else {
			free++
		}
	}
	perms := make([][]int, len(alive))
	next := make([]int, len(alive))
	for i, n := range alive {
		perms[i] = maglevPerm(n, m)
	}
	for free > 0 {
		for i := range alive {
			for next[i] < m && t[perms[i][next[i]]] != "" {
				next[i]++
			}
			if next[i] < m {
				t[perms[i][next[i]]] = alive[i]
				free--
			}
			if free == 0 {
				break
			}
		}
	}
	return t
}

// FlowSlot is the slot the card hashes a 5-tuple to: CRC-32 (IEEE) over src IP, dst IP, src port,
// dst port and protocol in network order, modulo m.
func FlowSlot(h Header, m int) int {
	var b [13]byte
	binary.BigEndian.PutUint32(b[0:], h.Src)
	binary.BigEndian.PutUint32(b[4:], h.Dst)
	binary.BigEndian.PutUint16(b[8:], h.Sport)
	binary.BigEndian.PutUint16(b[10:], h.Dport)
	b[12] = h.Proto
	return int(crc32.ChecksumIEEE(b[:]) % uint32(m))
}
