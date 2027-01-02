package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/clientcmd"
)

// valkeyGVR is the card's API: kind Valkey in group siliconetes.dev with the
// spec fields of Cozystack's Redis application (apps.cozystack.io) that
// matter for one card: replicas, size and authEnabled.
var valkeyGVR = schema.GroupVersionResource{Group: "siliconetes.dev", Version: "v1alpha1", Resource: "valkeys"}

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
	inf := f.ForResource(valkeyGVR).Informer()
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
	log.Printf("controller: watching %s", valkeyGVR.String())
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
	name := u.GetNamespace() + "/" + u.GetName()
	// an object already served at this generation needs nothing, unless the
	// process restarted and lost the instance (its keys live in card SRAM)
	if gen, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration"); gen == u.GetGeneration() {
		if phase, _, _ := unstructured.NestedString(u.Object, "status", "phase"); phase == "Ready" && c.m.Has(name) {
			return
		}
	}
	spec, _, _ := unstructured.NestedMap(u.Object, "spec")
	auth := true
	if v, ok, _ := unstructured.NestedBool(spec, "authEnabled"); ok {
		auth = v
	}
	password := ""
	secName := u.GetName() + "-auth"
	if auth {
		sec, err := c.kube.CoreV1().Secrets(u.GetNamespace()).Get(ctx, secName, metav1.GetOptions{})
		switch {
		case err == nil:
			password = string(sec.Data["password"])
		case apierrors.IsNotFound(err):
		default:
			c.setStatus(ctx, u, nil, "Failed", err.Error(), "")
			return
		}
		if password == "" {
			password = genPassword()
			want := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: secName, Namespace: u.GetNamespace(),
				OwnerReferences: []metav1.OwnerReference{{APIVersion: u.GetAPIVersion(), Kind: u.GetKind(), Name: u.GetName(), UID: u.GetUID()}}},
				Data: map[string][]byte{"password": []byte(password)}}
			if err == nil {
				sec.Data = want.Data
				_, err = c.kube.CoreV1().Secrets(u.GetNamespace()).Update(ctx, sec, metav1.UpdateOptions{})
			} else {
				_, err = c.kube.CoreV1().Secrets(u.GetNamespace()).Create(ctx, want, metav1.CreateOptions{})
			}
			if err != nil {
				c.setStatus(ctx, u, nil, "Failed", "auth secret: "+err.Error(), "")
				return
			}
		}
	}
	in, created, err := c.m.Ensure(name, 0, password)
	if err != nil {
		c.setStatus(ctx, u, nil, "Failed", err.Error(), "")
		return
	}
	msg := fmt.Sprintf("instance on card %s", c.cardName)
	if r, ok, _ := unstructured.NestedInt64(spec, "replicas"); ok && r > 1 {
		msg += fmt.Sprintf("; spec.replicas=%d, running 1 (replication between cards is not implemented)", r)
	}
	if created {
		log.Printf("instance %s: created (auth %v)", name, auth)
	}
	sn := ""
	if auth {
		sn = secName
	}
	c.setStatus(ctx, u, in, "Ready", msg, sn)
}

func (c *controller) setStatus(ctx context.Context, u *unstructured.Unstructured, in *Instance, phase, msg, secret string) {
	u = u.DeepCopy()
	st := map[string]any{"phase": phase, "message": msg, "card": c.cardName, "observedGeneration": u.GetGeneration()}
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
	}
	if secret != "" {
		st["authSecret"] = secret
	}
	u.Object["status"] = st
	if _, err := c.dyn.Resource(valkeyGVR).Namespace(u.GetNamespace()).UpdateStatus(ctx, u, metav1.UpdateOptions{}); err != nil {
		log.Printf("status %s/%s: %v", u.GetNamespace(), u.GetName(), err)
	}
}
