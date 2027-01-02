package netcard

import (
	"fmt"
	"hash/fnv"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// Tables is the full content of the card's tables, one element per hardware entry.
type Tables struct {
	Svc    []SvcEntry   // S
	SvcKey []string     // S: "ns/name:port/PROTO", "" for a free entry
	EP     []EPEntry    // S*E
	Maglev []int        // S*M: endpoint index per slot
	Ident  []IdentEntry // I
	Rules  []RuleEntry  // R

	RuleOrigin map[int]string    // rule index -> "ns/policy" (first policy that produced it)
	IDLabels   map[uint16]string // identity -> labels it stands for
	IPName     map[uint32]string // address -> "ns/pod" or "node/name"
	SvcAff     map[int]bool      // services with ClientIP affinity
	Warnings   []string          // entries that did not fit
}

// Compiler turns cluster state into card tables. It keeps service indices and Maglev tables
// between runs, so a change moves as few entries and flows as possible.
type Compiler struct {
	P      Params
	svcIdx map[string]int
	mg     map[string][]string
}

func NewCompiler(p Params) *Compiler {
	return &Compiler{P: p, svcIdx: map[string]int{}, mg: map[string][]string{}}
}

func sortedKV(m map[string]string) string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	var b strings.Builder
	for _, k := range ks {
		b.WriteString(k + "=" + m[k] + ",")
	}
	return b.String()
}

func blockKey(b IPBlock) string {
	ex := append([]string(nil), b.Except...)
	sort.Strings(ex)
	return b.CIDR + "-" + strings.Join(ex, "-")
}

// idHash derives a label identity in [IDFirst, 65535] from the identity key.
func idHash(key string) uint16 {
	h := fnv.New32a()
	h.Write([]byte(key))
	return uint16(IDFirst + h.Sum32()%(65536-IDFirst))
}

type namedKey struct {
	name  string
	proto uint8
}

type portSpec struct {
	proto  uint8
	lo, hi uint16
	named  string // resolve against the destination
}

// Compile builds all tables for the given state.
func (c *Compiler) Compile(st *State) *Tables {
	p := c.P
	t := &Tables{
		Svc: make([]SvcEntry, p.S), SvcKey: make([]string, p.S), EP: make([]EPEntry, p.S*p.E),
		Maglev: make([]int, p.S*p.M), Ident: make([]IdentEntry, p.I), Rules: make([]RuleEntry, p.R),
		RuleOrigin: map[int]string{}, IDLabels: map[uint16]string{}, IPName: map[uint32]string{}, SvcAff: map[int]bool{},
	}
	c.compileServices(st, t)
	c.compilePolicy(st, t)
	return t
}

type podRef struct {
	pod *Pod
	ip  uint32
	id  uint16
}

func (c *Compiler) compilePolicy(st *State, t *Tables) {
	nsLabels := map[string]map[string]string{}
	for _, n := range st.Namespaces {
		nsLabels[n.Name] = n.Labels
	}
	pols := append([]Policy(nil), st.Policies...)
	sort.Slice(pols, func(i, j int) bool {
		return pols[i].Namespace+"/"+pols[i].Name < pols[j].Namespace+"/"+pols[j].Name
	})
	// Every distinct ipBlock; membership of an address in them is part of its identity, so an
	// ipBlock peer is an exact set of identities for cluster addresses.
	blocks := map[string]IPBlock{}
	for _, pol := range pols {
		for _, rs := range [][]PolicyRule{pol.IngressRules, pol.EgressRules} {
			for _, r := range rs {
				for _, pe := range r.Peers {
					if pe.IPBlock != nil {
						blocks[blockKey(*pe.IPBlock)] = *pe.IPBlock
					}
				}
			}
		}
	}
	bkeys := make([]string, 0, len(blocks))
	for k := range blocks {
		bkeys = append(bkeys, k)
	}
	sort.Strings(bkeys)
	member := func(ip uint32) string {
		var b strings.Builder
		for i, k := range bkeys {
			if inBlock(blocks[k], ip) {
				b.WriteString(strconv.Itoa(i) + ",")
			}
		}
		return b.String()
	}

	// Pods with an address: identity key from namespace, pod labels, namespace labels, named
	// container ports and ipBlock membership.
	var pods []podRef
	keyOf := map[int]string{}
	for i := range st.Pods {
		pd := &st.Pods[i]
		ip, ok := ParseIP4(pd.IP)
		if !ok || pd.HostNetwork {
			continue
		}
		var np []string
		for _, cp := range pd.Ports {
			if cp.Name != "" {
				np = append(np, fmt.Sprintf("%s/%d/%d", cp.Name, ProtoNum(cp.Protocol), cp.Port))
			}
		}
		sort.Strings(np)
		key := "ns=" + pd.Namespace + "|l:" + sortedKV(pd.Labels) + "|nsl:" + sortedKV(nsLabels[pd.Namespace]) +
			"|np:" + strings.Join(np, ",") + "|cb:" + member(ip)
		keyOf[len(pods)] = key
		pods = append(pods, podRef{pod: pd, ip: ip})
	}
	// Deterministic numbering: keys in sorted order, linear probing on a hash collision.
	uniq := map[string]uint16{}
	var keys []string
	for _, k := range keyOf {
		if _, ok := uniq[k]; !ok {
			uniq[k] = 0
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	used := map[uint16]bool{}
	for _, k := range keys {
		id := idHash(k)
		for used[id] {
			id++
			if id < IDFirst {
				id = IDFirst
			}
		}
		used[id] = true
		uniq[k] = id
	}
	named := map[uint16]map[namedKey]int32{}
	for i := range pods {
		pods[i].id = uniq[keyOf[i]]
		id := pods[i].id
		pd := pods[i].pod
		if _, ok := t.IDLabels[id]; !ok {
			t.IDLabels[id] = "k8s:ns=" + pd.Namespace + " " + strings.TrimSuffix(sortedKV(pd.Labels), ",")
		}
		if named[id] == nil {
			named[id] = map[namedKey]int32{}
		}
		for _, cp := range pd.Ports {
			if cp.Name != "" {
				named[id][namedKey{cp.Name, ProtoNum(cp.Protocol)}] = cp.Port
			}
		}
		t.IPName[pods[i].ip] = pd.Namespace + "/" + pd.Name
	}
	t.IDLabels[IDHost] = "reserved:host"
	t.IDLabels[IDWorld] = "reserved:world"
	t.IDLabels[IDRemoteNode] = "reserved:remote-node"

	type addrID struct {
		ip uint32
		id uint16
	}
	var nodes []addrID
	for _, n := range st.Nodes {
		ip, ok := ParseIP4(n.IP)
		if !ok {
			continue
		}
		id := uint16(IDRemoteNode)
		if n.Name == st.Self {
			id = IDHost
		}
		nodes = append(nodes, addrID{ip, id})
		t.IPName[ip] = "node/" + n.Name
	}

	// Isolation: selected by a policy of that direction.
	ing, egr := map[uint32]bool{}, map[uint32]bool{}
	subjects := make([][]uint16, len(pols))
	for pi, pol := range pols {
		set := map[uint16]bool{}
		for _, pr := range pods {
			if pr.pod.Namespace == pol.Namespace && pol.PodSelector.Matches(pr.pod.Labels) {
				set[pr.id] = true
				if pol.Ingress {
					ing[pr.ip] = true
				}
				if pol.Egress {
					egr[pr.ip] = true
				}
			}
		}
		subjects[pi] = sortedIDs(set)
	}

	// Identity table.
	var ents []IdentEntry
	for _, pr := range pods {
		ents = append(ents, IdentEntry{Valid: true, IP: pr.ip, ID: pr.id, Ingress: ing[pr.ip], Egress: egr[pr.ip]})
	}
	for _, n := range nodes {
		ents = append(ents, IdentEntry{Valid: true, IP: n.ip, ID: n.id})
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].IP < ents[j].IP })
	if len(ents) > c.P.I {
		t.Warnings = append(t.Warnings, fmt.Sprintf("identity table full: %d addresses, %d entries", len(ents), c.P.I))
		ents = ents[:c.P.I]
	}
	copy(t.Ident, ents)

	podCIDR, _ := netip.ParsePrefix(st.PodCIDR)
	peerIDs := func(pol Policy, peers []Peer) []uint16 {
		if len(peers) == 0 {
			return []uint16{IDAny}
		}
		set := map[uint16]bool{}
		for _, pe := range peers {
			if pe.IPBlock != nil {
				for _, pr := range pods {
					if inBlock(*pe.IPBlock, pr.ip) {
						set[pr.id] = true
					}
				}
				for _, n := range nodes {
					if inBlock(*pe.IPBlock, n.ip) {
						set[n.id] = true
					}
				}
				// Addresses outside the cluster all carry WORLD: a block that reaches past the
				// pod CIDR allows WORLD.
				if bp, err := netip.ParsePrefix(pe.IPBlock.CIDR); err == nil &&
					!(podCIDR.IsValid() && podCIDR.Bits() <= bp.Bits() && podCIDR.Contains(bp.Addr())) {
					set[IDWorld] = true
				}
				continue
			}
			for _, pr := range pods {
				if pe.NamespaceSelector == nil {
					if pr.pod.Namespace != pol.Namespace {
						continue
					}
				} else if !pe.NamespaceSelector.Matches(nsLabels[pr.pod.Namespace]) {
					continue
				}
				if pe.PodSelector == nil || pe.PodSelector.Matches(pr.pod.Labels) {
					set[pr.id] = true
				}
			}
		}
		return sortedIDs(set)
	}
	portSpecs := func(ports []PolicyPort) []portSpec {
		if len(ports) == 0 {
			return []portSpec{{0, 0, 65535, ""}}
		}
		var out []portSpec
		for _, pp := range ports {
			pr := ProtoNum(pp.Protocol)
			switch n, err := strconv.Atoi(pp.Port); {
			case pp.Port == "":
				out = append(out, portSpec{pr, 0, 65535, ""})
			case err == nil:
				hi := n
				if pp.EndPort != 0 {
					hi = int(pp.EndPort)
				}
				out = append(out, portSpec{pr, uint16(n), uint16(hi), ""})
			default:
				out = append(out, portSpec{pr, 0, 0, pp.Port})
			}
		}
		return out
	}

	var rules []RuleEntry
	origin := map[RuleEntry]string{}
	add := func(r RuleEntry, from string) {
		if _, ok := origin[r]; ok {
			return
		}
		origin[r] = from
		rules = append(rules, r)
	}
	for pi, pol := range pols {
		name := pol.Namespace + "/" + pol.Name
		for _, dir := range []bool{false, true} {
			rs, on := pol.IngressRules, pol.Ingress
			if dir {
				rs, on = pol.EgressRules, pol.Egress
			}
			if !on {
				continue
			}
			for _, r := range rs {
				peers := peerIDs(pol, r.Peers)
				for _, ps := range portSpecs(r.Ports) {
					for _, s := range subjects[pi] {
						for _, pe := range peers {
							if ps.named == "" {
								add(RuleEntry{Valid: true, Egress: dir, Subject: s, Peer: pe, Proto: ps.proto, Lo: ps.lo, Hi: ps.hi}, name)
								continue
							}
							// A named port is the port of the destination pod: the subject for
							// ingress, the peer for egress (every identity when the peer is any).
							dsts := []uint16{s}
							if dir {
								dsts = []uint16{pe}
								if pe == IDAny {
									dsts = sortedIDs(keysOf(named))
								}
							}
							for _, d := range dsts {
								port, ok := named[d][namedKey{ps.named, ps.proto}]
								if !ok {
									continue
								}
								peer := pe
								if dir {
									peer = d
								}
								add(RuleEntry{Valid: true, Egress: dir, Subject: s, Peer: peer, Proto: ps.proto,
									Lo: uint16(port), Hi: uint16(port)}, name)
							}
						}
					}
				}
			}
		}
	}
	if len(rules) > c.P.R {
		t.Warnings = append(t.Warnings, fmt.Sprintf("rule table full: %d rules, %d entries (missing rules deny)", len(rules), c.P.R))
		rules = rules[:c.P.R]
	}
	copy(t.Rules, rules)
	for i, r := range rules {
		t.RuleOrigin[i] = origin[r]
	}
}

func keysOf(m map[uint16]map[namedKey]int32) map[uint16]bool {
	s := map[uint16]bool{}
	for k := range m {
		s[k] = true
	}
	return s
}

func sortedIDs(set map[uint16]bool) []uint16 {
	out := make([]uint16, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (c *Compiler) compileServices(st *State, t *Tables) {
	p := c.P
	type svcPort struct {
		key   string
		entry SvcEntry
		eps   []EPEntry
		names []string
	}
	var all []svcPort
	for _, s := range st.Services {
		vip, ok := ParseIP4(s.ClusterIP)
		if !ok {
			continue
		}
		for _, sp := range s.Ports {
			pr := ProtoNum(sp.Protocol)
			if pr == 0 {
				continue
			}
			tmo := s.AffinityTimeout
			if tmo <= 0 {
				tmo = 10800
			}
			if tmo > 65535 {
				tmo = 65535
			}
			e := SvcEntry{Valid: true, VIP: vip, Port: uint16(sp.Port), Proto: pr, Affinity: s.Affinity, AffinityTmo: uint16(tmo)}
			eps := endpointsOf(st, s, sp)
			if len(eps) > p.E {
				t.Warnings = append(t.Warnings, fmt.Sprintf("%s/%s:%d: %d endpoints, %d entries", s.Namespace, s.Name, sp.Port, len(eps), p.E))
				eps = eps[:p.E]
			}
			names := make([]string, len(eps))
			for i, ep := range eps {
				names[i] = fmt.Sprintf("%s:%d", IP4String(ep.IP), ep.Port)
			}
			all = append(all, svcPort{fmt.Sprintf("%s/%s:%d/%d", s.Namespace, s.Name, sp.Port, pr), e, eps, names})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].key < all[j].key })
	// Keep indices of services that still exist, give new ones the lowest free index.
	live := map[string]bool{}
	for _, sv := range all {
		live[sv.key] = true
	}
	taken := make([]bool, p.S)
	for k, i := range c.svcIdx {
		if !live[k] {
			delete(c.svcIdx, k)
			delete(c.mg, k)
		} else {
			taken[i] = true
		}
	}
	for _, sv := range all {
		idx, ok := c.svcIdx[sv.key]
		if !ok {
			idx = -1
			for i := range taken {
				if !taken[i] {
					idx = i
					break
				}
			}
			if idx < 0 {
				t.Warnings = append(t.Warnings, "service table full: "+sv.key+" left to kube-proxy")
				continue
			}
			taken[idx] = true
			c.svcIdx[sv.key] = idx
		}
		t.Svc[idx] = sv.entry
		t.SvcKey[idx] = sv.key
		if sv.entry.Affinity {
			t.SvcAff[idx] = true
		}
		for i, ep := range sv.eps {
			t.EP[idx*p.E+i] = ep
		}
		// Maglev: minimal disruption when backends only went away, full build otherwise.
		prev := c.mg[sv.key]
		var tbl []string
		switch {
		case len(sv.names) == 0:
			tbl = make([]string, p.M)
		case prev != nil && subset(sv.names, prev):
			tbl = MaglevRemove(prev, sv.names)
		default:
			tbl = MaglevBuild(sv.names, p.M)
		}
		c.mg[sv.key] = tbl
		pos := map[string]int{}
		for i, n := range sv.names {
			pos[n] = i
		}
		for s, n := range tbl {
			t.Maglev[idx*p.M+s] = pos[n]
		}
	}
}

func subset(a, b []string) bool {
	in := map[string]bool{}
	for _, x := range b {
		if x != "" {
			in[x] = true
		}
	}
	for _, x := range a {
		if !in[x] {
			return false
		}
	}
	return true
}

// endpointsOf lists the backends of one service port as kube-proxy would: ready endpoints, or
// serving terminating ones when none is ready; only this node's with internalTrafficPolicy Local.
func endpointsOf(st *State, s Service, sp ServicePort) []EPEntry {
	seen := map[uint32]bool{}
	var ready, term []EPEntry
	for _, sl := range st.Slices {
		if sl.Namespace != s.Namespace || sl.Service != s.Name {
			continue
		}
		port := int32(-1)
		for _, p := range sl.Ports {
			if p.Name == sp.Name && ProtoNum(p.Protocol) == ProtoNum(sp.Protocol) {
				port = p.Port
			}
		}
		if port < 0 {
			continue
		}
		for _, e := range sl.Endpoints {
			ip, ok := ParseIP4(e.IP)
			if !ok || seen[ip] || (s.InternalLocal && e.Node != st.Self) {
				continue
			}
			ent := EPEntry{Ready: true, IP: ip, Port: uint16(port)}
			switch {
			case e.Ready:
				seen[ip] = true
				ready = append(ready, ent)
			case e.Serving && e.Terminating:
				term = append(term, ent)
			}
		}
	}
	out := ready
	if len(out) == 0 {
		out = term
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IP != out[j].IP {
			return out[i].IP < out[j].IP
		}
		return out[i].Port < out[j].Port
	})
	return out
}
