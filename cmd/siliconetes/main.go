// siliconetes runs the emulated Kubernetes computer's storage subsystem: the Verilated object
// store engine behind the storage firmware, served to kube-apiserver as an etcd v3 endpoint.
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
)

func main() {
	listen := flag.String("listen", "0.0.0.0:2379", "etcd v3 gRPC listen address (host interface)")
	debug := flag.String("debug-listen", "0.0.0.0:8080", "chip statistics endpoint")
	journal := flag.String("journal", "/var/lib/siliconetes/nvm.journal", "NVM journal file (empty: volatile)")
	clockMHz := flag.Float64("clock-mhz", 50, "chip clock for converting cycles to time (ose_top after routing on sky130A: 52.2 MHz typical corner)")
	latSRAM := flag.Uint("lat-sram", 1, "SRAM latency in cycles")
	latDRAM := flag.Uint("lat-dram", 12, "DRAM latency in cycles")
	verbose := flag.Bool("v", false, "verbose logging")
	flag.Parse()
	if *verbose {
		logrus.SetLevel(logrus.DebugLevel)
	}

	ch := chip.New(chip.Config{Log2Buckets: 20, Log2Dirs: 19, Log2Slots: 22, Log2Ring: 22,
		LatSRAM: uint32(*latSRAM), LatDRAM: uint32(*latDRAM)})
	var j *store.Journal
	if *journal != "" && !*noNVM {
		var err error
		if j, err = store.OpenJournal(*journal); err != nil {
			logrus.Fatalf("journal: %v", err)
		}
	}
	st := store.New(ch, j)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	jpath := *journal
	if *noNVM {
		jpath = ""
	}
	powerOn(ctx, ch, st, jpath)

	gs := grpc.NewServer(
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 5 * time.Second}),
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 2 * time.Hour, Timeout: 20 * time.Second}),
		grpc.MaxRecvMsgSize(16<<20),
	)
	hostif.Serve(gs, server.New(st, "silicon", 5*time.Second, "3.5.21"))
	lis, err := net.Listen("tcp", *listen)
	if err != nil {
		logrus.Fatalf("listen: %v", err)
	}
	// one port, two protocols: gRPC (etcd v3) and HTTP/1.1 (/version, /health) like etcd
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
	go func() {
		if err := gs.Serve(grpcL); err != nil {
			logrus.Fatalf("serve: %v", err)
		}
	}()
	go func() { _ = mux.Serve() }()

	http.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		s := ch.Stats()
		ops := st.Metrics.Snapshot()
		type opOut struct {
			N                    uint64  `json:"n"`
			AvgCycles            float64 `json:"avg_cycles"`
			MinCycles, MaxCycles uint64
			AvgMicros            float64 `json:"avg_us"`
		}
		out := map[string]opOut{}
		for k, v := range ops {
			avg := float64(v.Cycles) / float64(v.N)
			out[k] = opOut{N: v.N, AvgCycles: avg, MinCycles: v.Min, MaxCycles: v.Max, AvgMicros: avg / *clockMHz}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"chip": s, "ops": out, "clock_mhz": *clockMHz, "watch_slow_path": st.Metrics.SlowPath(),
			"chip_seconds": float64(s.Cycles) / (*clockMHz * 1e6),
		})
	})
	// /trace?match=<key part>&path=<file.vcd>: trace the next write command on that key, signal by signal
	http.HandleFunc("/trace", func(w http.ResponseWriter, r *http.Request) {
		match, path := r.URL.Query().Get("match"), r.URL.Query().Get("path")
		if match == "" || path == "" {
			http.Error(w, "match and path are required", http.StatusBadRequest)
			return
		}
		done := st.TraceNext(match, path)
		select {
		case p := <-done:
			fmt.Fprintf(w, "%s\n", p)
		case <-time.After(120 * time.Second):
			http.Error(w, "no matching command within 120s", http.StatusGatewayTimeout)
		}
	})
	// /snapshot?path=<file>: copy the NVM journal as it stands (bank image for rollback)
	http.HandleFunc("/snapshot", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Query().Get("path")
		if path == "" {
			http.Error(w, "path is required", http.StatusBadRequest)
			return
		}
		rev, n, err := st.Snapshot(path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		fmt.Fprintf(w, "{\"path\":%q,\"revision\":%d,\"bytes\":%d}\n", path, rev, n)
	})
	go func() { _ = http.ListenAndServe(*debug, nil) }()

	fmt.Fprintf(os.Stderr, "siliconetes: object store engine online, etcd v3 host interface on %s\n", *listen)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	gs.Stop()
	if err := j.Close(); err != nil {
		logrus.Errorf("journal close: %v", err)
	}
}
