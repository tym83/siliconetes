package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/tym83/siliconetes/pkg/netcard"
)

const defaultSocket = "/run/siliconetes-netcard.sock"

type ruleStat struct {
	Index   int    `json:"index"`
	Policy  string `json:"policy"`
	Dir     string `json:"direction"`
	Subject string `json:"subject"`
	Peer    string `json:"peer"`
	Proto   string `json:"proto"`
	Ports   string `json:"ports"`
	Hits    uint32 `json:"hits"`
}

type svcStat struct {
	Index   int    `json:"index"`
	Service string `json:"service"`
	Packets uint32 `json:"packets"`
}

type status struct {
	Node          string         `json:"node"`
	LB            string         `json:"lb_mode"`
	Params        netcard.Params `json:"params"`
	Cycles        uint64         `json:"rtl_cycles"`
	TableWrites   uint64         `json:"table_writes"`
	Generation    int            `json:"table_generation"`
	Forwarded     uint32         `json:"rtl_forwarded"`
	DroppedPolicy uint32         `json:"rtl_dropped_policy"`
	DroppedNoBE   uint32         `json:"rtl_dropped_no_backend"`
	FlowLost      uint32         `json:"rtl_flow_records_lost"`
	Datapath      dpStats        `json:"datapath"`
	Rules         []ruleStat     `json:"rules"`
	Services      []svcStat      `json:"services"`
	Flows         []flowEvent    `json:"flows"`
}

func (d *datapath) status(nflows int) status {
	f := d.fw
	f.mu.Lock()
	p := f.card.Params()
	st := status{Node: f.node, LB: d.lbMode, Params: p, TableWrites: f.prog.Writes, Generation: f.gen}
	g := f.card.CtrGlobal()
	st.Forwarded, st.DroppedPolicy, st.DroppedNoBE, st.FlowLost = g[0], g[1], g[2], g[3]
	t := f.tables
	if t != nil {
		lbl := func(id uint16) string {
			if id == netcard.IDAny {
				return "any"
			}
			return fmt.Sprintf("%d %s", id, t.IDLabels[id])
		}
		for i, r := range t.Rules {
			if !r.Valid {
				continue
			}
			rs := ruleStat{Index: i, Policy: t.RuleOrigin[i], Dir: "ingress", Subject: lbl(r.Subject), Peer: lbl(r.Peer),
				Proto: "any", Ports: fmt.Sprintf("%d-%d", r.Lo, r.Hi), Hits: f.card.CtrRule(i)}
			if r.Egress {
				rs.Dir = "egress"
			}
			if r.Proto != 0 {
				rs.Proto = protoName(r.Proto)
			}
			st.Rules = append(st.Rules, rs)
		}
		for i, k := range t.SvcKey {
			if k != "" {
				st.Services = append(st.Services, svcStat{Index: i, Service: k, Packets: f.card.CtrSvc(i)})
			}
		}
	}
	st.Cycles = f.card.Cycles()
	f.mu.Unlock()
	st.Datapath = d.snapshot()
	st.Flows = d.fl.recent(nflows)
	return st
}

func (d *datapath) serveCtl(ctx context.Context, path string) error {
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		n := 20
		fmt.Sscan(r.URL.Query().Get("flows"), &n)
		json.NewEncoder(w).Encode(d.status(n))
	})
	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	return srv.Serve(ln)
}

func cmdStat(args []string) error {
	fs := flag.NewFlagSet("stat", flag.ExitOnError)
	sock := fs.String("socket", defaultSocket, "control socket")
	nfl := fs.Int("flows", 10, "recent flow-log records to print")
	asJSON := fs.Bool("json", false, "print the raw status")
	all := fs.Bool("all-rules", false, "print rules without hits too")
	fs.Parse(args)
	cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return net.Dial("unix", *sock) }}}
	resp, err := cl.Get(fmt.Sprintf("http://card/status?flows=%d", *nfl))
	if err != nil {
		return fmt.Errorf("card firmware not reachable: %w", err)
	}
	defer resp.Body.Close()
	var st status
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	dp := st.Datapath
	fmt.Printf("card on %s: %d clocks since power-on, %d table writes, tables generation %d, LB mode %s\n",
		st.Node, st.Cycles, st.TableWrites, st.Generation, st.LB)
	fmt.Printf("RTL counters: forwarded %d, dropped by policy %d, dropped without backend %d, flow records lost %d\n",
		st.Forwarded, st.DroppedPolicy, st.DroppedNoBE, st.FlowLost)
	avg := 0.0
	if dp.Packets > 0 {
		avg = float64(dp.VerdictNs) / float64(dp.Packets) / 1000
	}
	fmt.Printf("datapath: %d headers judged, pipeline latency %d..%d clocks, %.1f us per card call\n", dp.Packets, dp.LatencyMin, dp.LatencyMax, avg)
	if st.LB == "validate" {
		fmt.Printf("backend choice: card agreed with kube-proxy on %d connections, differed on %d\n", dp.LBAgree, dp.LBDiffer)
	}
	fmt.Println("rules:")
	for _, r := range st.Rules {
		if r.Hits > 0 || *all {
			fmt.Printf("  #%-3d %-28s %-7s %s <- %s %s %s: %d hits\n", r.Index, r.Policy, r.Dir, r.Subject, r.Peer, r.Proto, r.Ports, r.Hits)
		}
	}
	fmt.Println("recent flows:")
	for _, e := range st.Flows {
		fmt.Println("  " + e.text())
	}
	return nil
}
