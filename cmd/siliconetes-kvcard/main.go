// siliconetes-kvcard is the functional device model of the Valkey expansion
// card of the Kubernetes computer. It speaks RESP2 and RESP3 to Valkey and
// Redis clients, and every key lookup, insert, delete, integer increment,
// expiry check and SCAN step runs on the Verilated kv_probe engine
// (rtl/kvcard); CLUSTER KEYSLOT runs on the Verilated crc16_slot block. INFO
// siliconetes reports the RTL clocks. With --kubeconfig it serves the Valkey
// kind (valkeys.siliconetes.dev): every object becomes an instance on its own
// card.
//
//	siliconetes-kvcard serve [--listen 127.0.0.1:6379] [--requirepass P] [--kubeconfig F]
//	                         [--instance-host H] [--first-port 6380] [--card NAME] [--trace]
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		fmt.Fprintln(os.Stderr, "usage: siliconetes-kvcard serve [flags]")
		os.Exit(2)
	}
	if err := cmdServe(os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "siliconetes-kvcard:", err)
		os.Exit(1)
	}
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:6379", "address of the default instance")
	pass := fs.String("requirepass", "", "password of the default instance (empty: no AUTH)")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig of the cluster whose Valkey objects the card serves")
	instHost := fs.String("instance-host", "", "host name written into Valkey status (default: the listen host)")
	firstPort := fs.Int("first-port", 6380, "first port for instances created from Valkey objects")
	cardName := fs.String("card", "kvcard0", "card name written into Valkey status")
	trace := fs.Bool("trace", false, "log every client command with its engine commands and RTL clocks")
	fs.Parse(args)

	host, portS, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	port, _ := strconv.Atoi(portS)
	m := newManager(host, *firstPort, *trace)
	if _, _, err := m.Ensure("default", port, *pass); err != nil {
		return err
	}
	if *kubeconfig != "" {
		h := *instHost
		if h == "" {
			h = host
		}
		if err := runController(*kubeconfig, m, h, *cardName); err != nil {
			return err
		}
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	log.Printf("shutting down")
	return nil
}
