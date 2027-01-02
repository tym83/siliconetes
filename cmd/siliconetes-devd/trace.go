package main

import (
	"context"
	"flag"
	"fmt"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	corev1 "k8s.io/api/core/v1"
	resourceapi "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// cmdTrace watches ResourceSlices of the driver, DeviceTaintRules, ResourceClaims and Pods, and logs
// every state change with the local receive time. The watch runs on the same host clock as devd.
func cmdTrace(args []string) error {
	fs := flag.NewFlagSet("trace", flag.ExitOnError)
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig")
	ns := fs.String("namespace", "default", "namespace of the demo pods and claims")
	logPath := fs.String("log", "", "event log file (also printed)")
	fs.Parse(args)
	log, err := newEventLog("trace", *logPath)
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
	type src struct {
		name string
		w    func(metav1.ListOptions) (watch.Interface, error)
	}
	srcs := []src{
		{"slice", func(o metav1.ListOptions) (watch.Interface, error) {
			o.FieldSelector = "spec.driver=" + driverName
			return cs.ResourceV1().ResourceSlices().Watch(ctx, o)
		}},
		{"rule", func(o metav1.ListOptions) (watch.Interface, error) {
			return cs.ResourceV1().DeviceTaintRules().Watch(ctx, o)
		}},
		{"claim", func(o metav1.ListOptions) (watch.Interface, error) {
			return cs.ResourceV1().ResourceClaims(*ns).Watch(ctx, o)
		}},
		{"pod", func(o metav1.ListOptions) (watch.Interface, error) { return cs.CoreV1().Pods(*ns).Watch(ctx, o) }},
	}
	last := map[string]string{}
	events := make(chan string, 256)
	for _, s := range srcs {
		go func(s src) {
			rv := ""
			for ctx.Err() == nil {
				w, err := s.w(metav1.ListOptions{ResourceVersion: rv, AllowWatchBookmarks: true})
				if err != nil {
					events <- fmt.Sprintf("watch-error kind=%s err=%q", s.name, err)
					time.Sleep(time.Second)
					continue
				}
				for ev := range w.ResultChan() {
					if m, ok := ev.Object.(metav1.Object); ok {
						rv = m.GetResourceVersion()
					}
					if line := describe(ev); line != "" {
						events <- line
					}
				}
			}
		}(s)
	}
	log.Printf("trace-started namespace=%s", *ns)
	for {
		select {
		case <-ctx.Done():
			return nil
		case line := <-events:
			key := strings.SplitN(line, " state=", 2)[0]
			if last[key] == line {
				continue
			}
			last[key] = line
			log.Printf("%s", line)
		}
	}
}

func describe(ev watch.Event) string {
	if ev.Type == watch.Bookmark {
		return ""
	}
	verb := strings.ToLower(string(ev.Type))
	switch o := ev.Object.(type) {
	case *resourceapi.ResourceSlice:
		taints := map[string]bool{}
		for _, d := range o.Spec.Devices {
			for _, t := range d.Taints {
				taints[t.Key+"="+t.Value+":"+string(t.Effect)] = true
			}
		}
		return fmt.Sprintf("slice name=%s state=%s generation=%d devices=%d counterSets=%d taints=%s",
			o.Name, verb, o.Spec.Pool.Generation, len(o.Spec.Devices), len(o.Spec.SharedCounters), keys(taints))
	case *resourceapi.DeviceTaintRule:
		return fmt.Sprintf("rule name=%s state=%s key=%s effect=%s", o.Name, verb, o.Spec.Taint.Key, o.Spec.Taint.Effect)
	case *resourceapi.ResourceClaim:
		alloc := ""
		if o.Status.Allocation != nil {
			var ds []string
			for _, r := range o.Status.Allocation.Devices.Results {
				ds = append(ds, r.Pool+"/"+r.Device)
			}
			alloc = strings.Join(ds, ",")
		}
		return fmt.Sprintf("claim name=%s state=%s allocated=%s reservedFor=%d deleting=%v",
			o.Name, verb, alloc, len(o.Status.ReservedFor), o.DeletionTimestamp != nil)
	case *corev1.Pod:
		if ev.Type == watch.Deleted {
			return fmt.Sprintf("pod name=%s state=deleted", o.Name)
		}
		conds := map[string]bool{}
		for _, c := range o.Status.Conditions {
			if c.Status == corev1.ConditionTrue {
				conds[string(c.Type)] = true
			}
		}
		return fmt.Sprintf("pod name=%s state=%s phase=%s node=%s conditions=%s deleting=%v",
			o.Name, "seen", o.Status.Phase, o.Spec.NodeName, keys(conds), o.DeletionTimestamp != nil)
	}
	return ""
}

func keys(m map[string]bool) string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	if len(ks) == 0 {
		return "-"
	}
	return strings.Join(ks, ",")
}
