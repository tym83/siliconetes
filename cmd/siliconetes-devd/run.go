package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tym83/siliconetes/pkg/devcard"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/dynamic-resource-allocation/kubeletplugin"
)

const defaultSocket = "/run/siliconetes-devd.sock"

func condKey(cs []devcard.Condition) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.Key + "=" + c.Value + ":" + c.Effect + ";")
	}
	return b.String()
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	node := fs.String("node", os.Getenv("NODE_NAME"), "node name")
	kubeconfig := fs.String("kubeconfig", os.Getenv("KUBECONFIG"), "kubeconfig (empty: in-cluster)")
	withPlugin := fs.Bool("plugin", true, "serve the kubelet DRA plugin")
	partitions := fs.Bool("partitions", true, "publish MIG partitions through sharedCounters/consumesCounters")
	taintVia := fs.String("taint-via", "slice", "slice (ResourceSlice device taints) or rule (DeviceTaintRule)")
	sock := fs.String("socket", defaultSocket, "control socket")
	logPath := fs.String("log", "", "event log file (also printed)")
	cdiDir := fs.String("cdi-dir", "/var/run/cdi", "CDI spec directory")
	hz := fs.Uint64("cycles-per-ms", 100, "emulated clock: cycles per millisecond of wall time")
	fs.Parse(args)
	if *node == "" {
		return fmt.Errorf("--node is required")
	}
	log, err := newEventLog("devd", *logPath)
	if err != nil {
		return err
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", *kubeconfig)
	if err != nil {
		return err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	fw := devcard.NewFirmware(*node)
	fw.CyclesPerTick = *hz
	defer fw.Close()
	pub := NewPublisher(cs, *node, *partitions, *taintVia, log)
	if err := pub.Init(ctx); err != nil {
		return err
	}
	// the slot is empty at power-on: publish the empty pool
	if err := pub.Publish(ctx, nil, nil, "power-on"); err != nil {
		return err
	}
	pl := &plugin{fw: fw, pub: pub, cdiDir: *cdiDir, log: log, prepared: map[types.UID]bool{},
		health: make(chan struct{}, 1)}
	if *withPlugin {
		if err := os.MkdirAll(kubeletplugin.KubeletPluginsDir+"/"+driverName, 0o750); err != nil {
			return err
		}
		h, err := kubeletplugin.Start(ctx, pl, kubeletplugin.DriverName(driverName),
			kubeletplugin.KubeClient(cs), kubeletplugin.NodeName(*node), kubeletplugin.NodeUID(pub.nodeUID))
		if err != nil {
			return fmt.Errorf("start kubelet plugin: %w", err)
		}
		defer h.Stop()
		log.Printf("kubelet-plugin-started driver=%s", driverName)
	}
	go fw.Run(ctx)
	srv, err := serveCtl(*sock, fw, log)
	if err != nil {
		return err
	}
	defer srv.Close()
	log.Printf("started node=%s pool=%s generation=%d partitions=%v taint-via=%s clock=%dcycles/ms",
		*node, pub.pool, pub.gen, *partitions, *taintVia, *hz)

	var last string
	for {
		select {
		case <-ctx.Done():
			return nil
		case c := <-fw.Changes:
			switch c.Kind {
			case "added":
				card := c.Card
				for _, p := range c.Phases {
					log.Printf("rtl-phase event=plug cycle=%d delta=%d name=%q", p.Cycle, p.Delta, p.Name)
				}
				log.Printf("card-added cycle=%d product=%q vendor=0x%04x device=0x%04x uuid=%s memoryMiB=%d migSlices=%d bar0=0x%08x bar1=0x%08x link=%dx%d enumCycles=%d",
					c.Cycle, card.Product, card.Desc.Vendor, card.Desc.Device, card.UUID, card.MemoryMiB,
					card.MIGSlices, card.BARBase[0], card.BARBase[1], card.LinkSpeed, card.LinkWidth, card.EnumCycles)
				last = condKey(c.Health.Conditions())
				if err := pub.Publish(ctx, card, c.Health.Conditions(), "card-added"); err != nil {
					log.Printf("publish-error err=%q", err)
				}
			case "removed":
				for _, p := range c.Phases {
					log.Printf("rtl-phase event=unplug cycle=%d delta=%d name=%q", p.Cycle, p.Delta, p.Name)
				}
				log.Printf("card-removed cycle=%d", c.Cycle)
				last = ""
				if err := pub.Publish(ctx, nil, nil, "card-removed"); err != nil {
					log.Printf("publish-error err=%q", err)
				}
			case "health":
				conds := c.Health.Conditions()
				log.Printf("health source=%q cycle=%d temp=%d sbe=%d dbe=%d xid=%d status=0x%02x lost=%v",
					c.Message, c.Cycle, c.Health.TempC, c.Health.SBE, c.Health.DBE, c.Health.Xid, c.Health.Status, c.Health.Lost)
				if k := condKey(conds); k != last {
					last = k
					if err := pub.Publish(ctx, c.Card, conds, "health"); err != nil {
						log.Printf("publish-error err=%q", err)
					}
				}
				select {
				case pl.health <- struct{}{}:
				default:
				}
			default:
				log.Printf("card-%s cycle=%d msg=%q", c.Kind, c.Cycle, c.Message)
			}
		}
	}
}

// ---- control socket ----

var ctlOps = map[string]uint32{"plug": devcard.FiInsert, "unplug": devcard.FiRemove, "offbus": devcard.FiOffBus,
	"temp": devcard.FiTempRamp, "ecc": devcard.FiECCStorm, "dbe": devcard.FiECCStorm, "xid": devcard.FiXid,
	"linkerr": devcard.FiLinkError}

func serveCtl(path string, fw *devcard.Firmware, log *eventLog) (*http.Server, error) {
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/op", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		arg64, _ := strconv.ParseUint(r.URL.Query().Get("arg"), 0, 16)
		arg := uint32(arg64)
		switch name {
		case "repair":
			fw.Repair()
			log.Printf("ctl op=repair")
			fmt.Fprintln(w, "card repaired: Xid and ECC counters cleared, temperature ramping to 35 C")
			return
		case "status":
			card, h, st := fw.Snapshot()
			json.NewEncoder(w).Encode(map[string]any{"cycle": st.Cycle, "ltssm": devcard.LTSSMName[st.LTSSM%5],
				"linkUp": st.LinkUp == 1, "attached": st.Attached, "card": card, "health": h,
				"conditions": h.Conditions()})
			return
		case "dbe":
			arg = 0x8000 | 8 // 8 corrected errors, then an uncorrectable one (Xid 48)
		}
		op, ok := ctlOps[name]
		if !ok {
			http.Error(w, "unknown op "+name, http.StatusBadRequest)
			return
		}
		cyc := fw.Inject(op, arg)
		log.Printf("ctl op=%s fi_op=%d arg=%d cycle=%d", name, op, arg, cyc)
		fmt.Fprintf(w, "injected %s (gpu_card fi_op %d, arg %d) at cycle %d\n", name, op, arg, cyc)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go srv.Serve(ln)
	return srv, nil
}

func cmdCtl(args []string) error {
	fs := flag.NewFlagSet("ctl", flag.ExitOnError)
	sock := fs.String("socket", defaultSocket, "control socket")
	fs.Parse(args)
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: ctl plug|unplug|offbus|temp C|ecc N|dbe|xid CODE|linkerr N|repair|status")
	}
	arg := "0"
	if fs.NArg() > 1 {
		arg = fs.Arg(1)
	}
	c := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", *sock)
		}}}
	resp, err := c.Get("http://devd/op?name=" + fs.Arg(0) + "&arg=" + arg)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = os.Stdout.ReadFrom(resp.Body)
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return err
}
