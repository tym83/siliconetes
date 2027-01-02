package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	node := fs.String("node", os.Getenv("NODE_NAME"), "node name")
	server := fs.String("server", "", "API server URL (with --token-file and --ca-file)")
	tokenFile := fs.String("token-file", "", "service account token")
	caFile := fs.String("ca-file", "/etc/kubernetes/pki/ca.crt", "API server CA")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig (instead of --server)")
	statePath := fs.String("state", "", "offline: read cluster state from this JSON file instead of the API")
	lb := fs.String("lb", "card", "card: the card picks Service backends and the kernel NATs to them; validate: kube-proxy picks, the card's choice is logged")
	podCIDR := fs.String("pod-cidr", "10.244.0.0/16", "cluster pod CIDR")
	svcCIDR := fs.String("svc-cidr", "10.96.0.0/16", "Service CIDR")
	logDir := fs.String("log-dir", "/var/log/siliconetes-netcard", "flow log directory (flows.jsonl)")
	sock := fs.String("socket", defaultSocket, "control socket")
	quiet := fs.Bool("quiet", false, "do not print flow records to stdout")
	noNFT := fs.Bool("no-nft", false, "do not install nftables hooks (tables only)")
	fs.Parse(args)
	if *node == "" {
		return fmt.Errorf("--node is required")
	}
	if *lb != "card" && *lb != "validate" {
		return fmt.Errorf("--lb must be card or validate")
	}
	svcPfx, err := netip.ParsePrefix(*svcCIDR)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	fw := newFirmware(*node, *podCIDR, !*noNFT)
	defer fw.card.Close()
	p := fw.card.Params()
	log.Printf("card powered on: S=%d services, E=%d endpoints each, M=%d Maglev slots, I=%d identity entries, R=%d rules, flow-log FIFO %d",
		p.S, p.E, p.M, p.I, p.R, p.FL)
	fl, err := newFlowLog(*node, *logDir)
	if err != nil {
		return err
	}
	fl.quiet = *quiet
	dp := &datapath{fw: fw, lbMode: *lb, svcCIDR: svcPfx, fl: fl, start: time.Now(), pending: map[pendingKey]pendingLB{}}

	if *statePath != "" {
		st, err := loadState(*statePath)
		if err != nil {
			return err
		}
		fw.apply(st)
	} else {
		var cfg *rest.Config
		if *kubeconfig != "" {
			cfg, err = clientcmd.BuildConfigFromFlags("", *kubeconfig)
		} else if *server != "" {
			cfg = &rest.Config{Host: *server, BearerTokenFile: *tokenFile, TLSClientConfig: rest.TLSClientConfig{CAFile: *caFile}}
		} else {
			cfg, err = rest.InClusterConfig()
		}
		if err != nil {
			return err
		}
		cfg.QPS, cfg.Burst = 50, 100
		cs, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			return err
		}
		go fw.watchAPI(ctx, cs)
		// the card enters the packet path only once its tables hold the cluster state
		for fw.tablesReady() == false {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	go func() {
		if err := dp.serveCtl(ctx, *sock); err != nil && ctx.Err() == nil {
			log.Printf("control socket: %v", err)
		}
	}()
	errc := make(chan error, 2)
	go func() { errc <- serveQueue(ctx, queuePre, dp.handlePre) }()
	go func() { errc <- serveQueue(ctx, queuePost, dp.handlePost) }()
	time.Sleep(200 * time.Millisecond) // let both queues bind before packets are sent to them
	if !*noNFT {
		if err := nftOn(*podCIDR, *svcCIDR); err != nil {
			return err
		}
		fw.mu.Lock()
		fw.useNFT = true
		if fw.tables != nil {
			if err := nftBackends(fw.tables, p); err != nil {
				log.Printf("nat map: %v", err)
			}
		}
		fw.mu.Unlock()
		log.Printf("nftables hooks installed: new connections of %s and %s go through the card (queues %d, %d), LB mode %s",
			*podCIDR, *svcCIDR, queuePre, queuePost, *lb)
	}
	select {
	case <-ctx.Done():
	case err := <-errc:
		if err != nil {
			log.Printf("datapath: %v", err)
		}
		cancel()
	}
	// The nftables hooks stay: with the firmware gone, new pod connections are dropped.
	log.Printf("card firmware stopping; nftables hooks stay in place (new pod connections are dropped until the card is back)")
	return nil
}

func (f *firmware) tablesReady() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tables != nil
}
