package netcard

import (
	"net/netip"
	"strconv"
)

// RefAllowed is the reference evaluator: it applies the NetworkPolicy specification directly
// to the objects, without identities or compiled rules, for a connection from src to dst
// (dst is the pod address after DNAT). The card's compiled tables must agree with it.
func RefAllowed(st *State, src, dst uint32, proto uint8, dport uint16) bool {
	srcPod, dstPod := refPod(st, src), refPod(st, dst)
	if dstPod != nil {
		if sel := refSelecting(st, dstPod, false); len(sel) > 0 {
			ok := false
			for _, p := range sel {
				for _, r := range p.IngressRules {
					if refPeers(st, p, r.Peers, src) && refPorts(r.Ports, proto, dport, dstPod) {
						ok = true
					}
				}
			}
			if !ok {
				return false
			}
		}
	}
	if srcPod != nil {
		if sel := refSelecting(st, srcPod, true); len(sel) > 0 {
			ok := false
			for _, p := range sel {
				for _, r := range p.EgressRules {
					if refPeers(st, p, r.Peers, dst) && refPorts(r.Ports, proto, dport, dstPod) {
						ok = true
					}
				}
			}
			if !ok {
				return false
			}
		}
	}
	return true
}

func refPod(st *State, ip uint32) *Pod {
	for i := range st.Pods {
		p := &st.Pods[i]
		if v, ok := ParseIP4(p.IP); ok && v == ip && !p.HostNetwork {
			return p
		}
	}
	return nil
}

func refNS(st *State, name string) map[string]string {
	for _, n := range st.Namespaces {
		if n.Name == name {
			return n.Labels
		}
	}
	return nil
}

func refSelecting(st *State, pod *Pod, egress bool) []*Policy {
	var out []*Policy
	for i := range st.Policies {
		p := &st.Policies[i]
		if p.Namespace == pod.Namespace && p.PodSelector.Matches(pod.Labels) && ((egress && p.Egress) || (!egress && p.Ingress)) {
			out = append(out, p)
		}
	}
	return out
}

func refPeers(st *State, pol *Policy, peers []Peer, ip uint32) bool {
	if len(peers) == 0 {
		return true
	}
	for _, pe := range peers {
		if refPeer(st, pol, pe, ip) {
			return true
		}
	}
	return false
}

func refPeer(st *State, pol *Policy, pe Peer, ip uint32) bool {
	if pe.IPBlock != nil {
		return inBlock(*pe.IPBlock, ip)
	}
	pod := refPod(st, ip)
	if pod == nil {
		return false
	}
	if pe.NamespaceSelector == nil {
		if pod.Namespace != pol.Namespace {
			return false
		}
	} else if !pe.NamespaceSelector.Matches(refNS(st, pod.Namespace)) {
		return false
	}
	return pe.PodSelector == nil || pe.PodSelector.Matches(pod.Labels)
}

func inBlock(b IPBlock, ip uint32) bool {
	a := addr4(ip)
	pf, err := netip.ParsePrefix(b.CIDR)
	if err != nil || !pf.Contains(a) {
		return false
	}
	for _, e := range b.Except {
		if ef, err := netip.ParsePrefix(e); err == nil && ef.Contains(a) {
			return false
		}
	}
	return true
}

func refPorts(ports []PolicyPort, proto uint8, dport uint16, dstPod *Pod) bool {
	if len(ports) == 0 {
		return true
	}
	for _, pp := range ports {
		if ProtoNum(pp.Protocol) != proto {
			continue
		}
		if pp.Port == "" {
			return true
		}
		if n, err := strconv.Atoi(pp.Port); err == nil {
			hi := n
			if pp.EndPort != 0 {
				hi = int(pp.EndPort)
			}
			if int(dport) >= n && int(dport) <= hi {
				return true
			}
			continue
		}
		if dstPod != nil {
			for _, cp := range dstPod.Ports {
				if cp.Name == pp.Port && ProtoNum(cp.Protocol) == proto && cp.Port == int32(dport) {
					return true
				}
			}
		}
	}
	return false
}
