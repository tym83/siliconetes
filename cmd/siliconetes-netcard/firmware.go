package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/tym83/siliconetes/pkg/netcard"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

// firmware owns the card: it compiles cluster state into tables and programs them.
type firmware struct {
	mu      sync.Mutex // serializes table updates against the datapath
	card    *netcard.Card
	comp    *netcard.Compiler
	prog    *netcard.Programmer
	tables  *netcard.Tables
	node    string
	podCIDR string
	useNFT  bool // the nftables table is installed: keep its DNAT map in sync
	gen     int
	lastSt  *netcard.State
}

func newFirmware(node, podCIDR string, _ bool) *firmware {
	c := netcard.New()
	return &firmware{card: c, comp: netcard.NewCompiler(c.Params()), prog: netcard.NewProgrammer(c), node: node,
		podCIDR: podCIDR}
}

// apply compiles one snapshot and programs it into the card and the NAT map.
func (f *firmware) apply(st *netcard.State) {
	st.Self, st.PodCIDR = f.node, f.podCIDR
	t0 := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.comp.Compile(st)
	if f.useNFT {
		if err := nftBackends(t, f.card.Params()); err != nil {
			log.Printf("nat map: %v", err)
		}
	}
	w0 := f.prog.Writes
	n := f.prog.Apply(t)
	f.tables, f.lastSt = t, st
	f.gen++
	nr, ni, ns := 0, 0, 0
	for _, r := range t.Rules {
		if r.Valid {
			nr++
		}
	}
	for _, e := range t.Ident {
		if e.Valid {
			ni++
		}
	}
	for _, s := range t.Svc {
		if s.Valid {
			ns++
		}
	}
	log.Printf("tables gen %d: %d services, %d identity entries, %d rules; %d entries written (%d clocks of table writes) in %v",
		f.gen, ns, ni, nr, n, f.prog.Writes-w0, time.Since(t0).Round(time.Microsecond))
	for _, w := range t.Warnings {
		log.Printf("WARNING: %s", w)
	}
}

// watchAPI keeps the state in sync with the API server through informers.
func (f *firmware) watchAPI(ctx context.Context, cs kubernetes.Interface) {
	fac := informers.NewSharedInformerFactory(cs, 0)
	pods := fac.Core().V1().Pods()
	nss := fac.Core().V1().Namespaces()
	nodes := fac.Core().V1().Nodes()
	svcs := fac.Core().V1().Services()
	sls := fac.Discovery().V1().EndpointSlices()
	nps := fac.Networking().V1().NetworkPolicies()
	kick := make(chan struct{}, 1)
	h := cache.ResourceEventHandlerFuncs{
		AddFunc:    func(any) { nudge(kick) },
		UpdateFunc: func(any, any) { nudge(kick) },
		DeleteFunc: func(any) { nudge(kick) },
	}
	for _, inf := range []cache.SharedIndexInformer{pods.Informer(), nss.Informer(), nodes.Informer(), svcs.Informer(), sls.Informer(), nps.Informer()} {
		inf.AddEventHandler(h)
	}
	fac.Start(ctx.Done())
	fac.WaitForCacheSync(ctx.Done())
	log.Printf("informer caches synced")
	for {
		select {
		case <-ctx.Done():
			return
		case <-kick:
		}
		time.Sleep(20 * time.Millisecond) // coalesce bursts of events
		select {
		case <-kick:
		default:
		}
		st := &netcard.State{}
		pl, _ := pods.Lister().List(labels.Everything())
		for _, p := range pl {
			if cp, ok := convPod(p); ok {
				st.Pods = append(st.Pods, cp)
			}
		}
		nl, _ := nss.Lister().List(labels.Everything())
		for _, n := range nl {
			st.Namespaces = append(st.Namespaces, netcard.Namespace{Name: n.Name, Labels: n.Labels})
		}
		ndl, _ := nodes.Lister().List(labels.Everything())
		for _, n := range ndl {
			st.Nodes = append(st.Nodes, convNode(n))
		}
		sl, _ := svcs.Lister().List(labels.Everything())
		for _, s := range sl {
			st.Services = append(st.Services, convService(s))
		}
		esl, _ := sls.Lister().List(labels.Everything())
		for _, s := range esl {
			if cs, ok := convSlice(s); ok {
				st.Slices = append(st.Slices, cs)
			}
		}
		npl, _ := nps.Lister().List(labels.Everything())
		for _, np := range npl {
			st.Policies = append(st.Policies, convPolicy(np))
		}
		sort.Slice(st.Pods, func(i, j int) bool {
			return st.Pods[i].Namespace+"/"+st.Pods[i].Name < st.Pods[j].Namespace+"/"+st.Pods[j].Name
		})
		f.apply(st)
	}
}

func nudge(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// loadState reads a State snapshot from a JSON file (offline mode, no API server).
func loadState(path string) (*netcard.State, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st netcard.State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &st, nil
}
