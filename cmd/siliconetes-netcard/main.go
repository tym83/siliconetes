// siliconetes-netcard is the firmware of the cluster network card of one node of the Kubernetes
// computer. It watches Pods, Namespaces, Nodes, Services, EndpointSlices and NetworkPolicies,
// compiles them into the card's tables (security identities from labels, service and Maglev
// tables, policy rules), programs the Verilated card through its table-write port, and puts the
// card in the node's packet path: nftables sends the first packet of every new connection to or
// from a pod through NFQUEUE to the card, which returns forward or drop, and for a Service picks
// the backend that the kernel then NATs to.
//
//	siliconetes-netcard run  --node NODE [--server URL --token-file F --ca-file F | --kubeconfig F | --state F]
//	                         [--lb card|validate] [--pod-cidr C] [--svc-cidr C] [--log-dir D]
//	siliconetes-netcard stat [--socket S] [--flows N]
//	siliconetes-netcard nft-off                       remove the card's nftables table
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: siliconetes-netcard run|stat|nft-off ...")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "run":
		err = cmdRun(os.Args[2:])
	case "stat":
		err = cmdStat(os.Args[2:])
	case "nft-off":
		err = nftOff()
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "siliconetes-netcard:", err)
		os.Exit(1)
	}
}
