package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/tym83/siliconetes/pkg/netcard"
)

// flowEvent is one flow-log record of the card, decorated with names the way Hubble does.
type flowEvent struct {
	Time             time.Time `json:"time"`
	Node             string    `json:"node"`
	Stage            string    `json:"stage"` // pre (before DNAT) or post-dnat
	Verdict          string    `json:"verdict"`
	DropReason       string    `json:"drop_reason,omitempty"`
	Proto            string    `json:"proto"`
	Src              endpoint  `json:"source"`
	Dst              endpoint  `json:"destination"`
	Service          string    `json:"service,omitempty"` // VIP:port the client addressed
	CardBackend      string    `json:"card_backend,omitempty"`
	KubeProxyBackend string    `json:"kube_proxy_backend,omitempty"`
	Affinity         bool      `json:"affinity,omitempty"`
	Cycle            uint64    `json:"rtl_cycle"`
	Latency          uint64    `json:"rtl_latency_cycles"`
	Note             string    `json:"note,omitempty"`
}

type endpoint struct {
	IP       string `json:"ip"`
	Port     uint16 `json:"port"`
	Name     string `json:"name,omitempty"`
	Identity uint16 `json:"identity"`
	Labels   string `json:"labels,omitempty"`
}

type flowLog struct {
	mu    sync.Mutex
	node  string
	json  io.Writer
	text  io.Writer
	ring  []flowEvent
	quiet bool
}

func newFlowLog(node, dir string) (*flowLog, error) {
	fl := &flowLog{node: node, text: os.Stdout}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(dir+"/flows.jsonl", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		fl.json = f
	}
	return fl, nil
}

func protoName(p uint8) string {
	switch p {
	case netcard.ProtoTCP:
		return "TCP"
	case netcard.ProtoUDP:
		return "UDP"
	case netcard.ProtoSCTP:
		return "SCTP"
	case netcard.ProtoICMP:
		return "ICMP"
	}
	return fmt.Sprint(p)
}

// event decorates one RTL flow record. res is the card result of the same header.
func (l *flowLog) event(f netcard.Flow, res netcard.Result, t *netcard.Tables, stage string) flowEvent {
	ev := flowEvent{Time: time.Now().UTC(), Node: l.node, Stage: stage, Proto: protoName(f.Proto), Cycle: f.Cycle,
		Latency: res.Latency(), Affinity: res.AffHit}
	ev.Src = endpoint{IP: netcard.IP4String(f.Src), Port: f.Sport, Identity: res.SrcID}
	ev.Dst = endpoint{IP: netcard.IP4String(f.BackendIP), Port: f.BackendPort, Identity: res.DstID}
	if t != nil {
		ev.Src.Name, ev.Src.Labels = t.IPName[f.Src], t.IDLabels[res.SrcID]
		ev.Dst.Name, ev.Dst.Labels = t.IPName[f.BackendIP], t.IDLabels[res.DstID]
		if res.SvcHit {
			ev.Service = fmt.Sprintf("%s:%d", netcard.IP4String(f.Dst), f.Dport)
			if res.Svc < len(t.SvcKey) && t.SvcKey[res.Svc] != "" {
				ev.Service += " (" + t.SvcKey[res.Svc] + ")"
			}
			ev.CardBackend = fmt.Sprintf("%s:%d", netcard.IP4String(f.BackendIP), f.BackendPort)
		}
	}
	switch f.Verdict {
	case netcard.VerdictForward:
		ev.Verdict = "FORWARDED"
	case netcard.VerdictPolicy:
		ev.Verdict, ev.DropReason = "DROPPED", "POLICY_DENIED"
	default:
		ev.Verdict, ev.DropReason = "DROPPED", "NO_BACKEND"
	}
	return ev
}

func (e flowEvent) text() string {
	name := func(p endpoint) string {
		n := p.IP
		if p.Name != "" {
			n = p.Name
		}
		return fmt.Sprintf("%s:%d (ID:%d)", n, p.Port, p.Identity)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s: %s -> %s %s", e.Time.Format("15:04:05.000"), e.Node, name(e.Src), name(e.Dst), e.Proto)
	if e.Service != "" {
		fmt.Fprintf(&b, " via %s", e.Service)
	}
	if e.KubeProxyBackend != "" {
		fmt.Fprintf(&b, " card=%s kube-proxy=%s", e.CardBackend, e.KubeProxyBackend)
	}
	fmt.Fprintf(&b, " %s", e.Verdict)
	if e.DropReason != "" {
		fmt.Fprintf(&b, " (%s)", e.DropReason)
	}
	fmt.Fprintf(&b, " [%s, cycle %d, %d clocks]", e.Stage, e.Cycle, e.Latency)
	return b.String()
}

func (l *flowLog) write(e flowEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ring = append(l.ring, e)
	if len(l.ring) > 200 {
		l.ring = l.ring[len(l.ring)-200:]
	}
	if l.json != nil {
		b, _ := json.Marshal(e)
		l.json.Write(append(b, '\n'))
	}
	if !l.quiet {
		fmt.Fprintln(l.text, e.text())
	}
}

func (l *flowLog) recent(n int) []flowEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.ring) {
		n = len(l.ring)
	}
	return append([]flowEvent(nil), l.ring[len(l.ring)-n:]...)
}
