// ks-vfu-pg serves the PostgreSQL card of the kube-silicon machine over vfio-user. Inserting the
// card runs a self-test on its Verilated blocks (pkg/pgcard: the crc32c block checksums the
// standard check string, the scan filter and MVCC visibility blocks are loaded with a page), whose
// cycle counts appear as the insertion phases in the card contract window, and starts the card
// firmware (cmd/siliconetes-pgcard serve) given after "--", which speaks the PostgreSQL wire
// protocol on its host port. Removing the card stops the firmware.
//
//	ks-vfu-pg -socket pg0.sock -ready tcp:127.0.0.1:5432 -- siliconetes-pgcard serve --listen 127.0.0.1:5432
package main

import (
	"flag"
	"fmt"
	"log"
	"strings"

	"github.com/tym83/siliconetes/pkg/pgcard"
	"github.com/tym83/siliconetes/pkg/vfu"
)

func selfTest() ([]vfu.Phase, error) {
	k := pgcard.New()
	defer k.Close()
	crc, cyc := k.CRC32C([]byte("123456789"))
	ps := []vfu.Phase{{Name: fmt.Sprintf("crc32c block: check value %08x", crc), Cycle: cyc, Delta: cyc}}
	if crc != 0xe3069283 {
		return ps, fmt.Errorf("crc32c block: check value %08x, want e3069283", crc)
	}
	page := make([]byte, 8192)
	lc, err := k.LoadPage(page)
	if err != nil {
		return ps, fmt.Errorf("page load: %v", err)
	}
	ps = append(ps, vfu.Phase{Name: "scan filter: empty heap page loaded", Cycle: cyc + lc, Delta: cyc + lc})
	return ps, nil
}

func main() {
	sock := flag.String("socket", "/tmp/ks-pg0.sock", "vfio-user socket")
	ready := flag.String("ready", "tcp:127.0.0.1:5432", "when the firmware serves")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	log.SetPrefix("ks-vfu-pg: ")
	c := &vfu.Card{Vendor: vfu.VendorKS, Device: vfu.DevPGCard, Class: 0x018000, Kind: 3, LinkSpeed: 4, LinkWidth: 4,
		SelfTest: selfTest, Cmd: flag.Args(), Ready: *ready,
		Text: "PostgreSQL wire protocol on " + strings.TrimPrefix(*ready, "tcp:"), Log: log.Printf}
	vfu.ServeCard(*sock, c, "PostgreSQL card (Verilated crc32c, scan_filter, mvcc_vis)")
}
