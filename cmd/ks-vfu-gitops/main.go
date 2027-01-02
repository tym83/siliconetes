// ks-vfu-gitops serves the GitOps card of the kube-silicon machine over vfio-user. Inserting the
// card runs a self-test on its Verilated blocks (pkg/gitops: the SHA-1 core hashes a known message,
// the YAML lexer tokenizes a manifest, the reconcile engine runs one pass), whose cycle counts
// appear as the insertion phases in the card contract window, and starts the card firmware
// (cmd/siliconetes-gitops) given after "--", which follows a git repository and applies it to the
// Kubernetes API. Removing the card stops the firmware.
//
//	ks-vfu-gitops -socket gitops0.sock -- siliconetes-gitops --repo R --path apps --name demo
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"log"

	"github.com/tym83/siliconetes/pkg/gitops"
	"github.com/tym83/siliconetes/pkg/vfu"
)

func selfTest() ([]vfu.Phase, error) {
	c := gitops.New()
	var total uint64
	var ps []vfu.Phase
	d, cyc := c.SHA1([]byte("abc"))
	total += cyc
	got := hex.EncodeToString(d[:])
	ps = append(ps, vfu.Phase{Name: "SHA-1 core: sha1(abc) " + got[:12], Cycle: total, Delta: total})
	if got != "a9993e364706816aba3e25717850c26c9cd0d89d" {
		return ps, fmt.Errorf("SHA-1 core: sha1(abc) = %s", got)
	}
	toks, cyc := c.Lex([]byte("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: demo\n"))
	total += cyc
	ps = append(ps, vfu.Phase{Name: fmt.Sprintf("YAML lexer: %d tokens", len(toks)), Cycle: total, Delta: total})
	acts, cyc := c.Reconcile([]gitops.Entry{{Key: 1, Spec: 7, Rep: 2}}, nil)
	total += cyc
	ps = append(ps, vfu.Phase{Name: fmt.Sprintf("reconcile engine: %d action(s)", len(acts)), Cycle: total, Delta: total})
	return ps, nil
}

func main() {
	sock := flag.String("socket", "/tmp/ks-gitops0.sock", "vfio-user socket")
	ready := flag.String("ready", "delay:1s", "when the firmware serves")
	info := flag.String("info", "GitOps card following a git repository", "what the card serves")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	log.SetPrefix("ks-vfu-gitops: ")
	c := &vfu.Card{Vendor: vfu.VendorKS, Device: vfu.DevGitOpsCard, Class: 0x0b4000, Kind: 2, LinkSpeed: 3, LinkWidth: 4,
		SelfTest: selfTest, Cmd: flag.Args(), Ready: *ready, Text: *info, Log: log.Printf}
	vfu.ServeCard(*sock, c, "GitOps card (Verilated SHA-1, YAML lexer, reconcile engine)")
}
