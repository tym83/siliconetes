// ks-vfu-ose serves the object store engine unit of the kube-silicon machine over vfio-user. The
// unit is pkg/store over the Verilated object store engine (rtl/ose via pkg/chip). The firmware
// writes its geometry from the signed manifest into CFG0..CFG5, runs the object log replay with
// CMD=REPLAY during boot, and enables the unit once the boot controller reports SERVING.
//
// Only when the unit is enabled does it open its test port: the host-facing etcd v3 bridge, kept
// so that the existing storage smoke test and tools can reach the object store inside the running
// VM. The bridge is a test port of the emulator, not a path of the machine: on the machine, API
// requests reach the object store from the API frontend unit. Clearing CTRL.ENABLE stops intake
// (the test port closes after the requests in flight), CMD=DRAIN flushes the object log to NVM,
// and a REPLAY on a running engine (after an NVM bank switch) rebuilds the engine with the
// geometry of the new manifest from the object log, so the data survives the upgrade.
//
// The firmware writes the wall clock from the RTC into the CLOCK register before the replay; with
// CLOCK at zero (a machine without an RTC) the lease-expiry comparator has no time source and keys
// written with a lease do not expire.
//
//	ks-vfu-ose -socket /run/ks/ose.sock -journal nvm.journal -listen 127.0.0.1:23790
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/k3s-io/kine/pkg/server"
	"github.com/sirupsen/logrus"
	"github.com/soheilhy/cmux"
	"google.golang.org/grpc"
	"google.golang.org/grpc/keepalive"

	"github.com/tym83/siliconetes/pkg/chip"
	"github.com/tym83/siliconetes/pkg/hostif"
	"github.com/tym83/siliconetes/pkg/store"
	"github.com/tym83/siliconetes/pkg/vfu"
)

const (
	cmdReplay = 1
	cmdDrain  = 2
	regRevLo  = 0x200
	regRevHi  = 0x204
	regCmdsLo = 0x208
	regKeys   = 0x20c
	regClock  = 0x210
)

// geometry defaults, used when the manifest leaves a CFG register at zero (the values of cmd/siliconetes)
var cfgDefault = [6]uint32{20, 19, 22, 22, 1, 12}
var cfgName = [6]string{"log2Buckets", "log2Dirs", "log2Slots", "log2Ring", "latSRAM", "latDRAM"}

type oseUnit struct {
	u        *vfu.Unit
	journal  string
	listen   string
	statsAt  string
	clockMHz float64

	mu     sync.Mutex
	ch     *chip.Chip
	st     *store.Store
	j      *store.Journal
	cancel context.CancelFunc
	clock  uint32
	gs     *grpc.Server
	lis    net.Listener
	stats  *http.Server
}

func (o *oseUnit) command(cmd uint32, args [4]uint32, cfg [32]uint32) vfu.Result {
	if cmd != cmdReplay && cmd != cmdDrain {
		return vfu.Result{Err: 2}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if cmd == cmdDrain {
		// intake has stopped (CTRL.ENABLE cleared): flush the object log to NVM
		if o.ch == nil {
			return vfu.Result{Err: 3}
		}
		err := o.j.Close()
		s := o.ch.Stats()
		log.Printf("DRAIN: revision %d, %d keys, object log flushed (err %v)", s.CurRev, s.KeysUsed, err)
		return vfu.Result{Res: [3]uint32{uint32(s.CurRev), s.KeysUsed, 0}}
	}
	rebuild := o.ch != nil
	if rebuild {
		// a REPLAY on a running engine follows an NVM bank switch: the engine restarts with the new
		// manifest's geometry and the object log replays into it
		if o.j == nil {
			return vfu.Result{Err: 3} // nothing to rebuild from: a volatile store keeps one life
		}
		_ = o.j.Close()
		o.cancel()
		old := o.ch
		time.AfterFunc(10*time.Second, old.Close) // after the old store's goroutines have seen the cancel
		log.Printf("REPLAY on a running engine: rebuilding from the object log")
	}
	var g [6]uint32
	for i := range g {
		g[i] = cfg[i]
		if g[i] == 0 {
			g[i] = cfgDefault[i]
		}
		log.Printf("geometry %s = %d%s", cfgName[i], g[i], map[bool]string{true: " (default)", false: " (manifest)"}[cfg[i] == 0])
	}
	o.ch = chip.New(chip.Config{Log2Buckets: g[0], Log2Dirs: g[1], Log2Slots: g[2], Log2Ring: g[3],
		LatSRAM: g[4], LatDRAM: g[5]})
	blank := args[0]&1 != 0
	if !blank && o.journal != "" && o.j == nil {
		j, err := store.OpenJournal(o.journal)
		if err != nil {
			log.Printf("journal: %v", err)
			return vfu.Result{Err: 4}
		}
		o.j = j
	}
	o.st = store.New(o.ch, o.j)
	o.st.NoLeaseExpiry = o.clock == 0
	if o.clock == 0 {
		log.Printf("CLOCK is 0: the machine has no real-time clock, leases will not expire")
	} else {
		log.Printf("CLOCK %s: lease expiry runs", time.Unix(int64(o.clock), 0).UTC().Format(time.RFC3339))
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.cancel = cancel
	s0 := o.ch.Stats()
	err := o.st.Start(ctx)
	s1 := o.ch.Stats()
	cycles := s1.Cycles - s0.Cycles
	log.Printf("REPLAY (blank %v): %d cycles [rtl cycles], %d OSE commands, revision %d, err %v", blank, cycles,
		s1.Commands-s0.Commands, s1.CurRev, err)
	r := vfu.Result{Cycles: cycles, Res: [3]uint32{uint32(s1.CurRev), uint32(s1.Commands - s0.Commands), 0}}
	if err != nil {
		r.Err = 6
	}
	return r
}

// disable stops intake: the test port stops accepting connections and finishes the requests in
// flight.
func (o *oseUnit) disable() {
	o.mu.Lock()
	gs, lis, stats := o.gs, o.lis, o.stats
	o.gs, o.lis, o.stats = nil, nil, nil
	o.mu.Unlock()
	if lis != nil {
		_ = lis.Close()
	}
	if gs != nil {
		done := make(chan struct{})
		go func() { gs.GracefulStop(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			gs.Stop() // watches stay open forever; they are closed after the in-flight unary requests
		}
	}
	if stats != nil {
		_ = stats.Close()
	}
	log.Printf("disabled: intake stopped, test port %s closed", o.listen)
}

func (o *oseUnit) enable(cfg [32]uint32) error {
	o.mu.Lock()
	st, ch := o.st, o.ch
	o.mu.Unlock()
	if st == nil {
		return fmt.Errorf("enable before replay")
	}
	gs := grpc.NewServer(
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 5 * time.Second}),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 2 * time.Hour, Timeout: 20 * time.Second}),
		grpc.MaxRecvMsgSize(16<<20),
	)
	hostif.Serve(gs, server.New(st, "silicon", 5*time.Second, "3.5.21"))
	lis, err := net.Listen("tcp", o.listen)
	if err != nil {
		return err
	}
	mux := cmux.New(lis)
	grpcL := mux.MatchWithWriters(cmux.HTTP2MatchHeaderFieldSendSettings("content-type", "application/grpc"))
	httpL := mux.Match(cmux.HTTP1Fast())
	hm := http.NewServeMux()
	hm.HandleFunc("/version", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"etcdserver":"3.5.21","etcdcluster":"3.5.0"}`))
	})
	hm.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"health":"true","reason":""}`))
	})
	go func() { _ = http.Serve(httpL, hm) }()
	go func() { _ = gs.Serve(grpcL) }()
	go func() { _ = mux.Serve() }()
	o.mu.Lock()
	o.gs, o.lis = gs, lis
	o.mu.Unlock()
	if o.statsAt != "" {
		sm := http.NewServeMux()
		sm.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
			s := ch.Stats()
			ops := st.Metrics.Snapshot()
			out := map[string]any{}
			for k, v := range ops {
				out[k] = map[string]any{"n": v.N, "avg_rtl_cycles": float64(v.Cycles) / float64(v.N),
					"min_rtl_cycles": v.Min, "max_rtl_cycles": v.Max}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"timing": "rtl cycles of the Verilated object store engine",
				"chip": s, "ops": out, "clock_mhz_assumed": o.clockMHz})
		})
		hs := &http.Server{Addr: o.statsAt, Handler: sm}
		o.mu.Lock()
		o.stats = hs
		o.mu.Unlock()
		go func() { _ = hs.ListenAndServe() }()
	}
	log.Printf("enabled: etcd v3 test port on %s, RTL statistics on %s/stats", o.listen, o.statsAt)
	return nil
}

func (o *oseUnit) readReg(off uint32) uint32 {
	o.mu.Lock()
	ch := o.ch
	o.mu.Unlock()
	if ch == nil {
		return 0
	}
	s := ch.Stats()
	switch off {
	case regRevLo:
		return uint32(s.CurRev)
	case regRevHi:
		return uint32(s.CurRev >> 32)
	case regCmdsLo:
		return uint32(s.Commands)
	case regKeys:
		return s.KeysUsed
	}
	return 0
}

func (o *oseUnit) readClock() uint32 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.clock
}

func main() {
	sock := flag.String("socket", "/tmp/ks-ose.sock", "vfio-user socket")
	journal := flag.String("journal", "", "NVM object log (empty: volatile)")
	listen := flag.String("listen", "127.0.0.1:23790", "etcd v3 test port, opened when the firmware enables the unit")
	stats := flag.String("stats", "127.0.0.1:23791", "RTL statistics endpoint (empty: off)")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	log.SetPrefix("ks-vfu-ose: ")
	logrus.SetFormatter(&logrus.TextFormatter{DisableColors: true, FullTimestamp: true})

	o := &oseUnit{journal: *journal, listen: *listen, statsAt: *stats, clockMHz: 50}
	o.u = &vfu.Unit{ID: vfu.DevOSE, Version: 1, Caps: vfu.CapRTL, Log: log.Printf, Ops: vfu.UnitOps{
		Command: o.command,
		Enable:  o.enable,
		Disable: o.disable,
		ReadReg: func(off uint32) uint32 {
			if off == regClock {
				return o.readClock()
			}
			return o.readReg(off)
		},
		WriteReg: func(off, v uint32) {
			if off == regClock {
				o.mu.Lock()
				o.clock = v
				o.mu.Unlock()
			}
		},
		TotalCycles: func() uint64 {
			o.mu.Lock()
			defer o.mu.Unlock()
			if o.ch == nil {
				return 0
			}
			return o.ch.Stats().Cycles
		},
		Attach: func() { log.Printf("attached: the object store engine is on the bus") },
		Detach: func() { log.Printf("detached") },
	}}
	s := &vfu.Server{Path: *sock, Dev: o.u, Log: log.Printf}
	if err := s.Listen(); err != nil {
		log.Fatal(err)
	}
	log.Printf("object store engine unit %04x:%04x on %s (pkg/store over Verilated ose_top)", vfu.VendorKS, vfu.DevOSE, *sock)
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		<-ch
		o.mu.Lock()
		if o.j != nil {
			_ = o.j.Close()
		}
		o.mu.Unlock()
		s.Close()
		os.Exit(0)
	}()
	log.Fatal(s.Serve())
}
