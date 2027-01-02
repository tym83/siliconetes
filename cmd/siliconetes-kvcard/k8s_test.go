package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"
)

// TestReconcile runs the controller on hack/kv-demo/manifests/example-valkey.yaml
// with fake API clients, then connects with the password from the Secret.
func TestReconcile(t *testing.T) {
	raw, err := os.ReadFile("../../hack/kv-demo/manifests/example-valkey.yaml")
	if err != nil {
		t.Fatal(err)
	}
	obj := map[string]any{}
	if err := yaml.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	u := &unstructured.Unstructured{Object: obj}
	u.SetGeneration(1)
	u.SetUID("uid-1")
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{valkeyGVR: "ValkeyList"})
	// created through the resource, because the fake tracker would guess the
	// plural of kind Valkey as "valkies"
	if _, err := dyn.Resource(valkeyGVR).Namespace("default").Create(context.Background(), u, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	kube := kubefake.NewSimpleClientset()
	m := newManager("127.0.0.1", 0, false)
	c := &controller{dyn: dyn, kube: kube, m: m, host: "127.0.0.1", cardName: "kvcard0"}
	c.reconcile(u)
	t.Cleanup(func() { m.Remove("default/cache") })

	ctx := context.Background()
	got, err := dyn.Resource(valkeyGVR).Namespace("default").Get(ctx, "cache", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	st := got.Object["status"].(map[string]any)
	t.Logf("status: %v", st)
	if st["phase"] != "Ready" || st["authSecret"] != "cache-auth" {
		t.Fatalf("status: %v", st)
	}
	sec, err := kube.CoreV1().Secrets("default").Get(ctx, "cache-auth", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sec.OwnerReferences) != 1 || len(sec.Data["password"]) == 0 {
		t.Fatalf("secret: %+v", sec)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", st["port"].(int64))
	anon := redis.NewClient(&redis.Options{Addr: addr})
	defer anon.Close()
	if err := anon.Ping(ctx).Err(); err == nil || !strings.Contains(err.Error(), "NOAUTH") {
		t.Fatalf("without password: %v", err)
	}
	cl := redis.NewClient(&redis.Options{Addr: addr, Password: string(sec.Data["password"])})
	defer cl.Close()
	if err := cl.Set(ctx, "k", "v", 0).Err(); err != nil {
		t.Fatal(err)
	}
	// the process restarted: the same object at the same generation is served again
	m.Remove("default/cache")
	c.reconcile(got)
	if !m.Has("default/cache") {
		t.Fatal("instance not recreated after restart")
	}
	// the password in the Secret is kept across reconciles
	sec2, _ := kube.CoreV1().Secrets("default").Get(ctx, "cache-auth", metav1.GetOptions{})
	if string(sec2.Data["password"]) != string(sec.Data["password"]) {
		t.Fatal("password changed on reconcile")
	}
}
