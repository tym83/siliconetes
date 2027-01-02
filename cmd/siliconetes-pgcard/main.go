// siliconetes-pgcard is the firmware of the PostgreSQL expansion card of the
// Kubernetes computer. It speaks the PostgreSQL wire protocol (v3.0 and 3.2),
// stores tables in PostgreSQL heap pages, keeps MVCC transactions and a WAL,
// and runs every sequential scan through the Verilated scan_filter and
// mvcc_vis blocks (rtl/pgcard); WAL record checksums come from the Verilated
// crc32c block. With --kubeconfig it serves the Postgres kind
// (postgreses.siliconetes.dev): every object becomes an instance on the card.
//
//	siliconetes-pgcard serve [--listen 127.0.0.1:5432] [--data-dir D] [--kubeconfig F]
//	                         [--instance-host H] [--first-port 5433] [--card NAME]
//	siliconetes-pgcard walverify FILE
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

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/pgcard/engine"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: siliconetes-pgcard serve|walverify ...")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = cmdServe(os.Args[2:])
	case "walverify":
		err = cmdWALVerify(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "siliconetes-pgcard:", err)
		os.Exit(1)
	}
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:5432", "address of the default instance")
	dataDir := fs.String("data-dir", "", "directory for the WAL of every instance (empty: WAL is checksummed but not written)")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig of the cluster whose Postgres objects the card serves")
	instHost := fs.String("instance-host", "", "host name written into Postgres status (default: the listen host)")
	firstPort := fs.Int("first-port", 5433, "first port for instances created from Postgres objects")
	cardName := fs.String("card", "pgcard0", "card name written into Postgres status")
	fs.Parse(args)

	card := pgcard.New()
	defer card.Close()
	host, portS, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	port, _ := strconv.Atoi(portS)
	m := newManager(card, *dataDir, host, *firstPort)
	if _, _, err := m.Ensure("default", port); err != nil {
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
	st := card.Stats()
	log.Printf("card stats: cycles=%d dma=%d scan=%d crc=%d pages=%d scans=%d tuples=%d crc_msgs=%d",
		st.Cycles, st.DMACycles, st.ScanCycles, st.CRCCycles, st.PagesLoaded, st.Scans, st.Tuples, st.CRCMsgs)
	return nil
}

func cmdWALVerify(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: walverify FILE")
	}
	f, err := os.Open(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	n, bad, err := engine.VerifyWAL(f)
	fmt.Printf("records=%d crc_mismatches=%d\n", n, bad)
	if err != nil {
		return err
	}
	if bad > 0 {
		return fmt.Errorf("%d records with a wrong xl_crc", bad)
	}
	return nil
}
