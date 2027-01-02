package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"net/netip"
	"sync"
	"time"

	nfqueue "github.com/florianl/go-nfqueue/v2"
	"github.com/mdlayher/netlink"
	"github.com/tym83/siliconetes/pkg/netcard"
)

// parseIPv4 extracts the header fields the card's parser presents: addresses, protocol and the
// first two 16-bit words of TCP, UDP or SCTP (ports); ICMP carries ports 0.
func parseIPv4(b []byte) (netcard.Header, bool) {
	if len(b) < 20 || b[0]>>4 != 4 {
		return netcard.Header{}, false
	}
	ihl := int(b[0]&15) * 4
	h := netcard.Header{Src: binary.BigEndian.Uint32(b[12:]), Dst: binary.BigEndian.Uint32(b[16:]), Proto: b[9]}
	frag := binary.BigEndian.Uint16(b[6:]) & 0x1fff
	switch h.Proto {
	case netcard.ProtoTCP, netcard.ProtoUDP, netcard.ProtoSCTP:
		if frag != 0 || len(b) < ihl+4 {
			return h, false
		}
		h.Sport = binary.BigEndian.Uint16(b[ihl:])
		h.Dport = binary.BigEndian.Uint16(b[ihl+2:])
	}
	return h, true
}

type pendingKey struct {
	src   uint32
	sport uint16
	proto uint8
}

// datapath feeds packets from the queues to the card and returns its verdicts.
type datapath struct {
	fw      *firmware
	lbMode  string // "card": the card picks the backend; "validate": kube-proxy picks, the card's choice is logged
	svcCIDR netip.Prefix
	fl      *flowLog
	start   time.Time

	mu      sync.Mutex
	pending map[pendingKey]pendingLB
	stats   dpStats
}

type pendingLB struct {
	res netcard.Result
	vip uint32
	vp  uint16
	at  time.Time
}

type dpStats struct {
	Packets, Forward, Drop, Deferred, Hairpin uint64
	LBAgree, LBDiffer                         uint64
	LatencyMin, LatencyMax                    uint64
	VerdictNs                                 uint64 // total time spent in the card call
}

func (d *datapath) now() uint16 { return uint16(time.Since(d.start) / time.Second) }

// judge runs one header through the card and logs the flow-log records it produced.
func (d *datapath) judge(h netcard.Header, stage string, extra func(*flowEvent)) netcard.Result {
	t0 := time.Now()
	d.fw.mu.Lock()
	res := d.fw.card.Run([]netcard.Header{h}, d.now())[0]
	flows := d.fw.card.Flows()
	t := d.fw.tables
	d.fw.mu.Unlock()
	el := time.Since(t0)
	d.mu.Lock()
	d.stats.Packets++
	d.stats.VerdictNs += uint64(el)
	lat := res.Latency()
	if d.stats.LatencyMin == 0 || lat < d.stats.LatencyMin {
		d.stats.LatencyMin = lat
	}
	if lat > d.stats.LatencyMax {
		d.stats.LatencyMax = lat
	}
	d.mu.Unlock()
	for _, f := range flows {
		ev := d.fl.event(f, res, t, stage)
		if extra != nil {
			extra(&ev)
		}
		d.fl.write(ev)
	}
	return res
}

func (d *datapath) handlePre(q *nfqueue.Nfqueue, a nfqueue.Attribute) int {
	if a.PacketID == nil || a.Payload == nil {
		return 0
	}
	id := *a.PacketID
	h, ok := parseIPv4(*a.Payload)
	if !ok {
		q.SetVerdict(id, nfqueue.NfAccept)
		return 0
	}
	isVIP := d.svcCIDR.Contains(netip.AddrFrom4([4]byte{byte(h.Dst >> 24), byte(h.Dst >> 16), byte(h.Dst >> 8), byte(h.Dst)}))
	hairpin := false
	res := d.judge(h, "pre", func(ev *flowEvent) {
		if ev.Service != "" && d.lbMode == "validate" {
			ev.Note = "policy judged again after kube-proxy DNAT"
		}
	})
	switch {
	case res.SvcHit && d.lbMode == "card" && res.Verdict == netcard.VerdictForward:
		hairpin = res.Dst == h.Src
		opts := []nfqueue.VerdictOption{nfqueue.WithMark(backendMark(res.Svc, res.EP))}
		if hairpin {
			opts = append(opts, nfqueue.WithConnMark(ctHairpin))
		}
		q.SetVerdictWithOption(id, nfqueue.NfAccept, opts...)
		d.count(func(s *dpStats) {
			s.Forward++
			if hairpin {
				s.Hairpin++
			}
		})
	case res.SvcHit && d.lbMode == "card" && res.Verdict == netcard.VerdictNoBackend:
		// No ready backend: kube-proxy's filter rule rejects the connection (ICMP port
		// unreachable or TCP reset), which tells the client at once instead of a timeout.
		q.SetVerdict(id, nfqueue.NfAccept)
		d.count(func(s *dpStats) { s.Drop++ })
	case res.SvcHit && d.lbMode == "validate":
		d.mu.Lock()
		d.pending[pendingKey{h.Src, h.Sport, h.Proto}] = pendingLB{res: res, vip: h.Dst, vp: h.Dport, at: time.Now()}
		d.mu.Unlock()
		q.SetVerdictWithOption(id, nfqueue.NfAccept, nfqueue.WithMark(markDefer))
		d.count(func(s *dpStats) { s.Deferred++ })
	case !res.SvcHit && isVIP:
		// A Service the card does not hold (table full or not yet programmed): kube-proxy NATs
		// it and the card judges the packet after the DNAT.
		q.SetVerdictWithOption(id, nfqueue.NfAccept, nfqueue.WithMark(markDefer))
		d.count(func(s *dpStats) { s.Deferred++ })
	case res.Verdict == netcard.VerdictForward:
		q.SetVerdict(id, nfqueue.NfAccept)
		d.count(func(s *dpStats) { s.Forward++ })
	default:
		q.SetVerdict(id, nfqueue.NfDrop)
		d.count(func(s *dpStats) { s.Drop++ })
	}
	return 0
}

// handlePost judges a packet after kube-proxy's DNAT: its destination is the real backend.
func (d *datapath) handlePost(q *nfqueue.Nfqueue, a nfqueue.Attribute) int {
	if a.PacketID == nil || a.Payload == nil {
		return 0
	}
	id := *a.PacketID
	h, ok := parseIPv4(*a.Payload)
	if !ok {
		q.SetVerdict(id, nfqueue.NfAccept)
		return 0
	}
	d.mu.Lock()
	k := pendingKey{h.Src, h.Sport, h.Proto}
	pl, had := d.pending[k]
	delete(d.pending, k)
	for pk, v := range d.pending {
		if time.Since(v.at) > 10*time.Second {
			delete(d.pending, pk)
		}
	}
	d.mu.Unlock()
	res := d.judge(h, "post-dnat", func(ev *flowEvent) {
		if !had {
			return
		}
		ev.Service = fmt.Sprintf("%s:%d", netcard.IP4String(pl.vip), pl.vp)
		ev.CardBackend = fmt.Sprintf("%s:%d", netcard.IP4String(pl.res.Dst), pl.res.Dport)
		ev.KubeProxyBackend = fmt.Sprintf("%s:%d", netcard.IP4String(h.Dst), h.Dport)
	})
	if had {
		d.count(func(s *dpStats) {
			if pl.res.Dst == h.Dst && pl.res.Dport == h.Dport {
				s.LBAgree++
			} else {
				s.LBDiffer++
			}
		})
	}
	if res.Verdict == netcard.VerdictForward {
		q.SetVerdict(id, nfqueue.NfAccept)
		d.count(func(s *dpStats) { s.Forward++ })
	} else {
		q.SetVerdict(id, nfqueue.NfDrop)
		d.count(func(s *dpStats) { s.Drop++ })
	}
	return 0
}

func (d *datapath) count(f func(*dpStats)) {
	d.mu.Lock()
	f(&d.stats)
	d.mu.Unlock()
}

func (d *datapath) snapshot() dpStats {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.stats
}

// serveQueue binds one NFQUEUE number and runs fn for every packet until ctx ends. It returns
// an error only when the queue cannot be bound.
func serveQueue(ctx context.Context, num uint16, fn func(*nfqueue.Nfqueue, nfqueue.Attribute) int) error {
	q, err := nfqueue.Open(&nfqueue.Config{NfQueue: num, MaxPacketLen: 128, MaxQueueLen: 4096, Copymode: nfqueue.NfQnlCopyPacket, WriteTimeout: 50 * time.Millisecond})
	if err != nil {
		return fmt.Errorf("queue %d: %w", num, err)
	}
	defer q.Close()
	if err := q.SetOption(netlink.NoENOBUFS, true); err != nil {
		log.Printf("queue %d: NoENOBUFS: %v", num, err)
	}
	err = q.RegisterWithErrorFunc(ctx, func(a nfqueue.Attribute) int { return fn(q, a) }, func(e error) int {
		if ctx.Err() != nil {
			return 1
		}
		log.Printf("queue %d: %v", num, e)
		return 0
	})
	if err != nil {
		return fmt.Errorf("queue %d: %w", num, err)
	}
	<-ctx.Done()
	return nil
}
