package main

import (
	"context"
	"testing"
	"time"

	"github.com/tym83/siliconetes/pkg/netcard"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
)

func ip4(s string) uint32 { v, _ := netcard.ParseIP4(s); return v }

func pod(ns, name, ip string, lbl map[string]string, ports ...corev1.ContainerPort) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name, Labels: lbl},
		Spec:   corev1.PodSpec{NodeName: "silicon-worker", Containers: []corev1.Container{{Name: "c", Ports: ports}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip}}
}

// TestWatchAPI runs the firmware's API path on a fake clientset: informers, conversion, compile,
// programming, then the card's verdicts; then a policy update through a watch event.
func TestWatchAPI(t *testing.T) {
	ns := func(n string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: n, Labels: map[string]string{"kubernetes.io/metadata.name": n}}}
	}
	tcp := corev1.ProtocolTCP
	name, port := "http", int32(8080)
	ready := true
	cs := fake.NewSimpleClientset(
		ns("shop"), ns("guest"),
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "silicon-worker"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "172.18.0.3"}}}},
		pod("shop", "web", "10.244.1.5", map[string]string{"app": "web"}, corev1.ContainerPort{Name: "http", ContainerPort: 8080, Protocol: tcp}),
		pod("shop", "frontend", "10.244.2.6", map[string]string{"app": "frontend"}),
		pod("guest", "frontend", "10.244.2.7", map[string]string{"app": "frontend"}),
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web"},
			Spec: corev1.ServiceSpec{ClusterIP: "10.96.7.7", Ports: []corev1.ServicePort{{Name: "http", Port: 80, Protocol: tcp, TargetPort: intstr.FromString("http")}}}},
		&discoveryv1.EndpointSlice{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-abc", Labels: map[string]string{discoveryv1.LabelServiceName: "web"}},
			AddressType: discoveryv1.AddressTypeIPv4, Ports: []discoveryv1.EndpointPort{{Name: &name, Port: &port, Protocol: &tcp}},
			Endpoints: []discoveryv1.Endpoint{{Addresses: []string{"10.244.1.5"}, Conditions: discoveryv1.EndpointConditions{Ready: &ready}}}},
		&networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "default-deny"},
			Spec: networkingv1.NetworkPolicySpec{PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress}}},
	)
	fw := newFirmware("silicon-worker", "10.244.0.0/16", false)
	defer fw.card.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go fw.watchAPI(ctx, cs)
	waitGen := func(g int) {
		for i := 0; i < 200; i++ {
			fw.mu.Lock()
			ok := fw.gen >= g
			fw.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("tables generation %d not reached", g)
	}
	waitGen(1)
	hs := []netcard.Header{
		{Src: ip4("10.244.2.6"), Dst: ip4("10.96.7.7"), Sport: 1000, Dport: 80, Proto: 6},
		{Src: ip4("10.244.2.7"), Dst: ip4("10.96.7.7"), Sport: 1001, Dport: 80, Proto: 6},
	}
	check := func(stage string, want ...uint8) {
		fw.mu.Lock()
		res := fw.card.Run(hs, 0)
		fw.mu.Unlock()
		for i, r := range res {
			t.Logf("%s: header %d verdict %d backend %s:%d ids %d->%d", stage, i, r.Verdict, netcard.IP4String(r.Dst), r.Dport, r.SrcID, r.DstID)
			if r.Verdict != want[i] || r.Dst != ip4("10.244.1.5") || r.Dport != 8080 {
				t.Fatalf("%s: header %d: %+v, want verdict %d to 10.244.1.5:8080", stage, i, r, want[i])
			}
		}
	}
	check("default-deny", netcard.VerdictPolicy, netcard.VerdictPolicy)
	fw.mu.Lock()
	g := fw.gen
	fw.mu.Unlock()
	httpPort := intstr.FromString("http")
	_, err := cs.NetworkingV1().NetworkPolicies("shop").Create(ctx, &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "allow-frontend"},
		Spec: networkingv1.NetworkPolicySpec{PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "frontend"}}}},
				Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &httpPort}}}}}}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitGen(g + 1)
	check("allow-frontend", netcard.VerdictForward, netcard.VerdictPolicy)
}
