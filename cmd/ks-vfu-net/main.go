// ks-vfu-net serves the cluster network card of the kube-silicon machine over vfio-user. Inserting
// the card into a slot of the running VM (QMP device_add vfio-user-pci,bus=ks-slotN,...) runs a
// self-test on the card's Verilated pipeline (pkg/netcard: parser, identity, service and policy
// tables), whose cycle counts appear as the insertion phases in the card contract window, and
// starts the card firmware (cmd/siliconetes-netcard run) given after "--", which puts the card
// into the node's packet path. Removing the card (device_del) stops the firmware and, with
// -stop, takes the card's nftables hooks out of the packet path.
//
//	ks-vfu-net -socket net0.sock -stop "siliconetes-netcard nft-off" -- siliconetes-netcard run --node n --state s.json
package main

import (
	"flag"
	"fmt"
	"log"
	"strings"

	"github.com/tym83/siliconetes/pkg/netcard"
	"github.com/tym83/siliconetes/pkg/vfu"
)

func selfTest() ([]vfu.Phase, error) {
	c := netcard.New()
	defer c.Close()
	p := c.Params()
	c0 := c.Cycles()
	ps := []vfu.Phase{{Name: fmt.Sprintf("pipeline reset: S%d E%d R%d I%d", p.S, p.E, p.R, p.I), Cycle: c0}}
	src, _ := netcard.ParseIP4("10.244.1.6")
	dst, _ := netcard.ParseIP4("10.244.1.5")
	res := c.Run([]netcard.Header{{Src: src, Dst: dst, Sport: 40000, Dport: 8080, Proto: 6}}, 0)
	if len(res) != 1 {
		return ps, fmt.Errorf("pipeline returned %d results for one header", len(res))
	}
	r := res[0]
	ps = append(ps, vfu.Phase{Name: fmt.Sprintf("first header parsed, verdict %d", r.Verdict), Cycle: r.OutCycle,
		Delta: r.OutCycle - c0})
	ps = append(ps, vfu.Phase{Name: fmt.Sprintf("pipeline latency %d cycles", r.Latency()), Cycle: c.Cycles(),
		Delta: c.Cycles() - c0})
	return ps, nil
}

func main() {
	sock := flag.String("socket", "/tmp/ks-net0.sock", "vfio-user socket")
	ready := flag.String("ready", "unix:/run/siliconetes-netcard.sock", "when the firmware serves")
	stop := flag.String("stop", "", "command run after the firmware stopped on removal")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	log.SetPrefix("ks-vfu-net: ")
	c := &vfu.Card{Vendor: vfu.VendorKS, Device: vfu.DevNetCard, Class: 0x020000, Kind: 1, LinkSpeed: 4, LinkWidth: 8,
		SelfTest: selfTest, Cmd: flag.Args(), Ready: *ready, Stop: strings.Fields(*stop),
		Text: "network card in the packet path, control socket " + strings.TrimPrefix(*ready, "unix:"), Log: log.Printf}
	vfu.ServeCard(*sock, c, "network card (Verilated netcard pipeline)")
}
