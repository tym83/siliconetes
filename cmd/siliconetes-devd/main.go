// siliconetes-devd is the device card firmware of one node of the Kubernetes computer. It clocks
// the Verilated expansion slot (xbus + GPU card + event fabric), enumerates the card on discovery,
// publishes it as a DRA ResourceSlice, turns health faults into device taints, publishes an empty
// pool at a new generation on removal, and serves the kubelet DRA plugin for the node.
//
//	siliconetes-devd run   --node NODE [--kubeconfig F] [--plugin] [--socket S] [--log F]
//	siliconetes-devd ctl   [--socket S] plug|unplug|offbus|temp C|ecc N|dbe|xid CODE|linkerr N|repair|status
//	siliconetes-devd trace [--kubeconfig F] [--namespace NS]   watch timestamps for the timing trace
//	siliconetes-devd timing DEVD_LOG TRACE_LOG                 compute the timing report
//	siliconetes-devd selftest                                  RTL-only hot-plug run, no cluster
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: siliconetes-devd run|ctl|trace|timing|selftest ...")
		os.Exit(2)
	}
	var err error
	args := os.Args[2:]
	switch os.Args[1] {
	case "run":
		err = cmdRun(args)
	case "ctl":
		err = cmdCtl(args)
	case "trace":
		err = cmdTrace(args)
	case "timing":
		err = cmdTiming(args)
	case "selftest":
		err = cmdSelftest(args)
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "siliconetes-devd:", err)
		os.Exit(1)
	}
}
