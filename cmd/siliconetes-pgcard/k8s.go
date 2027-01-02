package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
)

// postgresGVR is the card's API: kind Postgres in group siliconetes.dev, with
// the spec fields of Cozystack's Postgres application (apps.cozystack.io)
// that matter for a single card: replicas, size, users and databases.
var postgresGVR = schema.GroupVersionResource{Group: "siliconetes.dev", Version: "v1alpha1", Resource: "postgreses"}

type controller struct {
	dyn      dynamic.Interface
	kube     kubernetes.Interface
	m        *Manager
	host     string
	cardName string
}

func runController(kubeconfig string, m *Manager, host, cardName string) error {
	cfg, err := clientcmd.BuildConfigFromFlags("", kubeconfig)
	if err != nil {
		return err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return err
	}
	c := &controller{dyn: dyn, kube: kube, m: m, host: host, cardName: cardName}
	f := dynamicinformer.NewDynamicSharedInformerFactory(dyn, 10*time.Minute)
	inf := f.ForResource(postgresGVR).Informer()
	inf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(o any) { c.reconcile(o.(*unstructured.Unstructured)) },
		UpdateFunc: func(_, o any) { c.reconcile(o.(*unstructured.Unstructured)) },
		DeleteFunc: func(o any) {
			if d, ok := o.(cache.DeletedFinalStateUnknown); ok {
				o = d.Obj
			}
			u := o.(*unstructured.Unstructured)
			c.m.Remove(u.GetNamespace() + "/" + u.GetName())
		},
	})
	go inf.Run(make(chan struct{}))
	log.Printf("controller: watching %s", postgresGVR.String())
	return nil
}

func genPassword() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (c *controller) reconcile(u *unstructured.Unstructured) {
	ctx := context.Background()
	if u.GetDeletionTimestamp() != nil {
		return
	}
	// an object already served at this generation needs nothing, unless the
	// card restarted and lost the instance (its pages live in card memory)
	if gen, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration"); gen == u.GetGeneration() {
		if phase, _, _ := unstructured.NestedString(u.Object, "status", "phase"); phase == "Ready" && c.m.Has(u.GetNamespace()+"/"+u.GetName()) {
			return
		}
	}
	name := u.GetNamespace() + "/" + u.GetName()
	spec, _, _ := unstructured.NestedMap(u.Object, "spec")
	in, created, err := c.m.Ensure(name, 0)
	if err != nil {
		c.setStatus(ctx, u, nil, "Failed", err.Error(), nil, nil)
		return
	}
	// credentials: spec passwords win, then the existing Secret, then new random ones
	secName := u.GetName() + "-credentials"
	sec, err := c.kube.CoreV1().Secrets(u.GetNamespace()).Get(ctx, secName, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		c.setStatus(ctx, u, in, "Failed", err.Error(), nil, nil)
		return
	}
	exists := err == nil
	old := map[string]string{}
	if exists {
		for k, v := range sec.Data {
			old[k] = string(v)
		}
	}
	creds := map[string]string{}
	users, _, _ := unstructured.NestedMap(spec, "users")
	for uname, uv := range users {
		pw, _, _ := unstructured.NestedString(asMap(uv), "password")
		if pw == "" {
			pw = old[uname]
		}
		if pw == "" {
			pw = genPassword()
		}
		creds[uname] = pw
	}
	if old["postgres"] != "" {
		creds["postgres"] = old["postgres"]
	} else {
		creds["postgres"] = genPassword()
	}

	e := in.Engine
	e.Mu.Lock()
	if sz, ok, _ := unstructured.NestedString(spec, "size"); ok {
		if q, err := resource.ParseQuantity(sz); err == nil {
			e.MaxBytes = q.Value()
		}
	}
	e.EnsureUser("postgres", creds["postgres"]).Super = true
	for uname, pw := range creds {
		if uname != "postgres" {
			e.EnsureUser(uname, pw)
		}
	}
	dbs, _, _ := unstructured.NestedMap(spec, "databases")
	var dbNames []string
	for dbName, dv := range dbs {
		dbNames = append(dbNames, dbName)
		admins, _, _ := unstructured.NestedStringSlice(asMap(dv), "roles", "admin")
		readers, _, _ := unstructured.NestedStringSlice(asMap(dv), "roles", "readonly")
		owner := "postgres"
		if len(admins) > 0 {
			owner = admins[0]
		}
		e.CreateDatabase(dbName, owner)
		for _, a := range admins {
			if usr := e.Users[a]; usr != nil {
				usr.Grant(dbName, "admin")
			}
		}
		for _, r := range readers {
			if usr := e.Users[r]; usr != nil {
				usr.Grant(dbName, "readonly")
			}
		}
	}
	e.Mu.Unlock()
	sort.Strings(dbNames)
	var userNames []string
	for n := range creds {
		userNames = append(userNames, n)
	}
	sort.Strings(userNames)

	data := map[string][]byte{}
	for k, v := range creds {
		data[k] = []byte(v)
	}
	want := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secName, Namespace: u.GetNamespace(),
		OwnerReferences: []metav1.OwnerReference{{APIVersion: u.GetAPIVersion(), Kind: u.GetKind(), Name: u.GetName(), UID: u.GetUID()}}},
		Data: data}
	if !exists {
		_, err = c.kube.CoreV1().Secrets(u.GetNamespace()).Create(ctx, want, metav1.CreateOptions{})
	} else {
		sec.Data = data
		_, err = c.kube.CoreV1().Secrets(u.GetNamespace()).Update(ctx, sec, metav1.UpdateOptions{})
	}
	if err != nil {
		c.setStatus(ctx, u, in, "Failed", "credentials secret: "+err.Error(), dbNames, userNames)
		return
	}
	msg := fmt.Sprintf("instance on card %s, %d database(s)", c.cardName, len(dbNames))
	if r, ok, _ := unstructured.NestedInt64(spec, "replicas"); ok && r > 1 {
		msg += fmt.Sprintf("; spec.replicas=%d, running 1 (WAL streaming to replica cards is not implemented)", r)
	}
	if created {
		log.Printf("instance %s: created databases %v users %v", name, dbNames, userNames)
	}
	c.setStatus(ctx, u, in, "Ready", msg, dbNames, userNames)
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func (c *controller) setStatus(ctx context.Context, u *unstructured.Unstructured, in *Instance, phase, msg string, dbs, users []string) {
	u = u.DeepCopy()
	st := map[string]any{
		"phase":              phase,
		"message":            msg,
		"card":               c.cardName,
		"observedGeneration": u.GetGeneration(),
	}
	cond := map[string]any{"type": "Ready", "status": "False", "reason": phase, "message": msg,
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339)}
	if phase == "Ready" {
		cond["status"] = "True"
	}
	st["conditions"] = []any{cond}
	if in != nil {
		st["host"] = c.host
		st["port"] = int64(in.Port)
		st["instance"] = in.Name
		st["credentialsSecret"] = u.GetName() + "-credentials"
	}
	if dbs != nil {
		st["databases"] = toAny(dbs)
	}
	if users != nil {
		st["users"] = toAny(users)
	}
	u.Object["status"] = st
	if _, err := c.dyn.Resource(postgresGVR).Namespace(u.GetNamespace()).UpdateStatus(ctx, u, metav1.UpdateOptions{}); err != nil {
		log.Printf("status %s/%s: %v", u.GetNamespace(), u.GetName(), err)
	}
}

func toAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}
