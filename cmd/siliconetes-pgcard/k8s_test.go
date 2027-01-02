package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"

	"os"

	"github.com/tym83/siliconetes/pkg/pgcard"
)

// TestReconcile runs the controller on hack/pg-demo/manifests/example-postgres.yaml
// with fake API clients and then logs in with the generated credentials.
func TestReconcile(t *testing.T) {
	raw, err := os.ReadFile("../../hack/pg-demo/manifests/example-postgres.yaml")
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
	scheme := runtime.NewScheme()
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{postgresGVR: "PostgresList"}, u)
	kube := kubefake.NewSimpleClientset()
	card := pgcard.New()
	t.Cleanup(card.Close)
	_, in0 := startCardOn(t, card)
	m := in0
	c := &controller{dyn: dyn, kube: kube, m: m, host: "127.0.0.1", cardName: "pgcard0"}
	c.reconcile(u)

	ctx := context.Background()
	got, err := dyn.Resource(postgresGVR).Namespace("default").Get(ctx, "shop", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	st := got.Object["status"].(map[string]any)
	t.Logf("status: %v", st)
	if st["phase"] != "Ready" || fmt.Sprint(st["databases"]) != "[orders]" {
		t.Fatalf("status: %v", st)
	}
	sec, err := kube.CoreV1().Secrets("default").Get(ctx, "shop-credentials", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(sec.OwnerReferences) != 1 || len(sec.Data["app"]) == 0 || len(sec.Data["analyst"]) == 0 {
		t.Fatalf("secret: %+v", sec)
	}
	port := st["port"].(int64)
	dsn := func(user string) string {
		return fmt.Sprintf("postgres://%s:%s@127.0.0.1:%d/orders?sslmode=disable", user, sec.Data[user], port)
	}
	app, err := pgx.Connect(ctx, dsn("app"))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(ctx)
	if _, err := app.Exec(ctx, "CREATE TABLE o (id int4, total int8)"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Exec(ctx, "INSERT INTO o VALUES (1, 100), (2, 250)"); err != nil {
		t.Fatal(err)
	}
	ro, err := pgx.Connect(ctx, dsn("analyst"))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close(ctx)
	var sum int64
	if err := ro.QueryRow(ctx, "SELECT sum(total) FROM o").Scan(&sum); err != nil || sum != 350 {
		t.Fatalf("readonly select: %d %v", sum, err)
	}
	if _, err := ro.Exec(ctx, "DELETE FROM o"); err == nil || !strings.Contains(err.Error(), "25006") {
		t.Fatalf("readonly role runs read-only transactions (25006): %v", err)
	}
	if _, err := pgx.Connect(ctx, strings.Replace(dsn("app"), ":"+string(sec.Data["app"]), ":wrong", 1)); err == nil {
		t.Fatal("wrong password accepted")
	}
	// a second database of the same card keeps its own catalog
	if _, err := pgx.Connect(ctx, fmt.Sprintf("postgres://app:%s@127.0.0.1:%d/postgres?sslmode=disable", sec.Data["app"], port)); err == nil {
		t.Fatal("app may not connect to database postgres")
	}
	// the card restarted: the same object at the same generation is served again
	m.Remove("default/shop")
	c.reconcile(got)
	if !m.Has("default/shop") {
		t.Fatal("instance not recreated after restart")
	}
}
