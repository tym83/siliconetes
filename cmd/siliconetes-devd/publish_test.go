package main

import (
	"context"
	"os"
	"testing"

	"github.com/tym83/siliconetes/pkg/devcard"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// plugCard runs the Verilated slot until the card is enumerated.
func plugCard(t *testing.T) (*devcard.Firmware, *devcard.Card) {
	fw := devcard.NewFirmware("worker")
	fw.Inject(devcard.FiInsert, 0)
	for i := 0; i < 50; i++ {
		fw.Advance(50)
		select {
		case c := <-fw.Changes:
			if c.Kind == "added" {
				return fw, c.Card
			}
		default:
		}
	}
	t.Fatal("card not added")
	return nil, nil
}

func TestPublishLifecycle(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "uid-1"}})
	log, _ := newEventLog("test", "")
	log.w = os.Stderr
	p := NewPublisher(cs, "worker", true, "slice", log)
	if err := p.Init(ctx); err != nil {
		t.Fatal(err)
	}
	if dcs, _ := cs.ResourceV1().DeviceClasses().List(ctx, metav1.ListOptions{}); len(dcs.Items) != 2 {
		t.Fatalf("want 2 DeviceClasses, got %d", len(dcs.Items))
	}
	fw, card := plugCard(t)
	defer fw.Close()
	if err := p.Publish(ctx, card, nil, "card-added"); err != nil {
		t.Fatal(err)
	}
	ds, err := cs.ResourceV1().ResourceSlices().Get(ctx, "worker-gpu.siliconetes.io-devices", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cnt, err := cs.ResourceV1().ResourceSlices().Get(ctx, "worker-gpu.siliconetes.io-counters", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if ds.Spec.Pool.Generation != 1 || ds.Spec.Pool.ResourceSliceCount != 2 || len(ds.Spec.Devices) != 13 {
		t.Fatalf("devices slice: gen %d count %d devices %d", ds.Spec.Pool.Generation, ds.Spec.Pool.ResourceSliceCount, len(ds.Spec.Devices))
	}
	if len(cnt.Spec.SharedCounters) != 1 || cnt.Spec.Devices != nil || *cnt.Spec.NodeName != "worker" {
		t.Fatalf("counters slice %+v", cnt.Spec)
	}
	whole := ds.Spec.Devices[0]
	if *whole.Attributes["productName"].StringValue != "NVIDIA H100 SXM5 80GB" || func() string { q := whole.Capacity["memory"].Value; return q.String() }() != "80Gi" {
		t.Fatalf("whole GPU %+v", whole)
	}
	if ds.OwnerReferences[0].UID != "uid-1" {
		t.Fatal("owner reference to the node missing")
	}

	conds := []devcard.Condition{{Key: "gpu.siliconetes.io/ecc-uncorrectable", Value: "1", Effect: "NoExecute"}}
	if err := p.Publish(ctx, card, conds, "health"); err != nil {
		t.Fatal(err)
	}
	ds, _ = cs.ResourceV1().ResourceSlices().Get(ctx, ds.Name, metav1.GetOptions{})
	if ds.Spec.Pool.Generation != 2 || len(ds.Spec.Devices[5].Taints) != 1 || ds.Spec.Devices[5].Taints[0].Effect != "NoExecute" {
		t.Fatalf("taint not published: %+v", ds.Spec.Devices[5].Taints)
	}

	if err := p.Publish(ctx, nil, nil, "card-removed"); err != nil {
		t.Fatal(err)
	}
	ds, _ = cs.ResourceV1().ResourceSlices().Get(ctx, ds.Name, metav1.GetOptions{})
	if ds.Spec.Pool.Generation != 3 || len(ds.Spec.Devices) != 0 || ds.Spec.Pool.ResourceSliceCount != 1 {
		t.Fatalf("empty pool: %+v", ds.Spec.Pool)
	}
	if _, err := cs.ResourceV1().ResourceSlices().Get(ctx, cnt.Name, metav1.GetOptions{}); err == nil {
		t.Fatal("counters slice not deleted")
	}

	// a restarted devd continues the generation sequence
	p2 := NewPublisher(cs, "worker", true, "slice", log)
	if err := p2.Init(ctx); err != nil || p2.gen != 3 {
		t.Fatalf("restart generation %d err %v", p2.gen, err)
	}

	// DeviceTaintRule mode
	p3 := NewPublisher(cs, "worker", true, "rule", log)
	p3.Init(ctx)
	if err := p3.Publish(ctx, card, conds, "health"); err != nil {
		t.Fatal(err)
	}
	rules, _ := cs.ResourceV1().DeviceTaintRules().List(ctx, metav1.ListOptions{})
	if len(rules.Items) != 1 || *rules.Items[0].Spec.DeviceSelector.Pool != "worker" {
		t.Fatalf("rules %+v", rules.Items)
	}
	p3.Publish(ctx, card, nil, "health")
	if rules, _ = cs.ResourceV1().DeviceTaintRules().List(ctx, metav1.ListOptions{}); len(rules.Items) != 0 {
		t.Fatal("rule not removed")
	}
}
