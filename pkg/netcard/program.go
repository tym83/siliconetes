package netcard

// Programmer writes compiled tables into a card through its programming port. It keeps a copy
// of what the card holds and writes only the entries that changed.
type Programmer struct {
	Card   *Card
	shadow map[[2]int][3]uint32 // (table, address) -> data
	Writes uint64               // table writes issued since power-on
}

func NewProgrammer(c *Card) *Programmer {
	return &Programmer{Card: c, shadow: map[[2]int][3]uint32{}}
}

func (p *Programmer) write(tbl, addr int, d [3]uint32) bool {
	k := [2]int{tbl, addr}
	if old, ok := p.shadow[k]; ok && old == d {
		return false
	}
	if _, ok := p.shadow[k]; !ok && d == ([3]uint32{}) {
		p.shadow[k] = d // the card resets this entry to zero
		if tbl != TblMaglev {
			return false
		}
	}
	p.Card.Prog(tbl, addr, d)
	p.shadow[k] = d
	p.Writes++
	return true
}

// Apply programs the tables and returns the number of entries written. It flushes the ClientIP
// affinity table when a service with affinity changed its service or endpoint entries.
func (p *Programmer) Apply(t *Tables) int {
	pr := p.Card.Params()
	n := 0
	flush := false
	for s := 0; s < pr.S; s++ {
		ch := p.write(TblSvc, s, t.Svc[s].Encode())
		if ch {
			n++
		}
		for e := 0; e < pr.E; e++ {
			if p.write(TblEP, s*pr.E+e, t.EP[s*pr.E+e].Encode()) {
				ch = true
				n++
			}
		}
		for m := 0; m < pr.M; m++ {
			if p.write(TblMaglev, s*pr.M+m, maglevEncode(t.Maglev[s*pr.M+m])) {
				n++
			}
		}
		if ch && t.SvcAff[s] {
			flush = true
		}
	}
	for i := 0; i < pr.I; i++ {
		if p.write(TblIdent, i, t.Ident[i].Encode()) {
			n++
		}
	}
	for i := 0; i < pr.R; i++ {
		if p.write(TblRule, i, t.Rules[i].Encode()) {
			n++
		}
	}
	if flush {
		p.Card.Prog(TblAffFlush, 0, [3]uint32{})
		p.Writes++
		n++
	}
	return n
}
