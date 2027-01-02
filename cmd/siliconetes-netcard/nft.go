package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"sort"
	"strings"

	"github.com/tym83/siliconetes/pkg/netcard"
)

const (
	nftTable  = "siliconetes-netcard"
	queuePre  = 110 // first packet of a new connection, before kube-proxy's DNAT
	queuePost = 111 // deferred: after kube-proxy's DNAT
	// Packet marks returned with a verdict. 0x5cSS00EE: DNAT to endpoint EE of service SS,
	// chosen by the card. markDefer: judge again after kube-proxy's DNAT. Bits 14 and 15 stay
	// clear: kube-proxy uses them for its masquerade and drop marks.
	markBackend = 0x5c000000
	markDefer   = 0x5d000001
	// Conntrack mark of a hairpin connection (a pod reaching itself through a Service): the
	// kernel masquerades it, as kube-proxy does.
	ctHairpin = 0x5c0000aa
)

func backendMark(svc, ep int) uint32 { return markBackend | uint32(svc)<<16 | uint32(ep) }

func nftRun(script string) error {
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("nft: %v: %s", err, out.String())
	}
	return nil
}

// nftOn installs the card's hooks. Without a process bound to a queue the kernel drops the
// packets sent to it (no "bypass" flag): a node whose card is off passes no new pod connections.
func nftOn(podCIDR, svcCIDR string) error {
	s := fmt.Sprintf(`table ip %[1]s
delete table ip %[1]s
table ip %[1]s {
	map backends {
		type mark : ipv4_addr . inet_service
	}
	chain card_pre {
		type filter hook prerouting priority -150; policy accept;
		ct state != new accept
		meta l4proto != { tcp, udp, sctp, icmp } accept
		ip saddr %[2]s queue num %[4]d
		ip daddr { %[2]s, %[3]s } queue num %[4]d
	}
	chain card_dnat {
		type nat hook prerouting priority -101; policy accept;
		meta mark and 0xff000000 == 0x%08[6]x meta l4proto { tcp, udp, sctp } dnat ip addr . port to meta mark map @backends
	}
	chain card_post {
		type filter hook prerouting priority -90; policy accept;
		meta mark 0x%08[7]x meta mark set 0 queue num %[5]d
		meta mark and 0xff000000 == 0x%08[6]x meta mark set 0
	}
	chain card_hairpin {
		type nat hook postrouting priority 99; policy accept;
		ct mark 0x%08[8]x masquerade
	}
}
`, nftTable, podCIDR, svcCIDR, queuePre, queuePost, markBackend, markDefer, ctHairpin)
	return nftRun(s)
}

func nftOff() error {
	return nftRun(fmt.Sprintf("table ip %[1]s\ndelete table ip %[1]s\n", nftTable))
}

// nftBackends replaces the DNAT map with the card's endpoint table: the kernel's NAT executes
// the backend choice the card returns as a packet mark.
func nftBackends(t *netcard.Tables, p netcard.Params) error {
	var els []string
	for s := 0; s < p.S; s++ {
		if !t.Svc[s].Valid {
			continue
		}
		for e := 0; e < p.E; e++ {
			ep := t.EP[s*p.E+e]
			if ep.Ready {
				els = append(els, fmt.Sprintf("0x%08x : %s . %d", backendMark(s, e), netcard.IP4String(ep.IP), ep.Port))
			}
		}
	}
	sort.Strings(els)
	var b strings.Builder
	fmt.Fprintf(&b, "flush map ip %s backends\n", nftTable)
	if len(els) > 0 {
		fmt.Fprintf(&b, "add element ip %s backends { %s }\n", nftTable, strings.Join(els, ", "))
	}
	return nftRun(b.String())
}
