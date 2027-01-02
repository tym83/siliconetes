// smoke exercises the emulated chip through the real etcd v3 client, the way kube-apiserver does.
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func check(cond bool, msg string, args ...interface{}) {
	if !cond {
		fmt.Printf("FAIL: "+msg+"\n", args...)
		os.Exit(1)
	}
	fmt.Printf("ok:   "+msg+"\n", args...)
}

func main() {
	ep := "127.0.0.1:23790"
	if len(os.Args) > 1 {
		ep = os.Args[1]
	}
	// the key prefix: a second run against the same store uses another one (smoke EP /run2/registry)
	prefix := "/registry"
	if len(os.Args) > 2 {
		prefix = os.Args[2]
	}
	c, err := clientv3.New(clientv3.Config{Endpoints: []string{ep}, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	kv := c.KV
	w := c.Watch(ctx, prefix+"/pods/", clientv3.WithPrefix(), clientv3.WithPrevKV())
	time.Sleep(200 * time.Millisecond)

	// create (the apiserver form: txn with mod_revision == 0)
	key := prefix + "/pods/default/nginx"
	t, err := kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", 0)).
		Then(clientv3.OpPut(key, "v1")).Else(clientv3.OpGet(key)).Commit()
	check(err == nil && t.Succeeded, "create %s rev=%d", key, t.Header.Revision)
	r1 := t.Header.Revision
	t, _ = kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", 0)).
		Then(clientv3.OpPut(key, "v1")).Else(clientv3.OpGet(key)).Commit()
	check(!t.Succeeded, "second create fails (key exists)")
	// optimistic update
	t, _ = kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", r1)).
		Then(clientv3.OpPut(key, "v2")).Else(clientv3.OpGet(key)).Commit()
	check(t.Succeeded, "update with matching resourceVersion %d", r1)
	r2 := t.Header.Revision
	t, _ = kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", r1)).
		Then(clientv3.OpPut(key, "v3")).Else(clientv3.OpGet(key)).Commit()
	check(!t.Succeeded, "update with stale resourceVersion %d is rejected", r1)
	g, _ := kv.Get(ctx, key)
	check(len(g.Kvs) == 1 && string(g.Kvs[0].Value) == "v2" && g.Kvs[0].ModRevision == r2 && g.Kvs[0].CreateRevision == r1,
		"get returns v2 mod=%d create=%d", r2, r1)
	g, _ = kv.Get(ctx, key, clientv3.WithRev(r1))
	check(len(g.Kvs) == 1 && string(g.Kvs[0].Value) == "v1", "historical get at rev %d returns v1", r1)
	for i := 0; i < 5; i++ {
		k := fmt.Sprintf(prefix+"/pods/kube-system/p%d", i)
		kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(k), "=", 0)).Then(clientv3.OpPut(k, "x")).Commit()
	}
	kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(prefix+"/services/a"), "=", 0)).Then(clientv3.OpPut(prefix+"/services/a", "s")).Commit()
	l, _ := kv.Get(ctx, prefix+"/pods/", clientv3.WithPrefix())
	check(len(l.Kvs) == 6, "prefix list returns 6 pods (got %d)", len(l.Kvs))
	sorted := true
	for i := 1; i < len(l.Kvs); i++ {
		if string(l.Kvs[i-1].Key) >= string(l.Kvs[i].Key) {
			sorted = false
		}
	}
	check(sorted, "list is sorted by key")
	l, _ = kv.Get(ctx, prefix+"/pods/", clientv3.WithPrefix(), clientv3.WithLimit(2))
	check(len(l.Kvs) == 2 && l.More && l.Count == 6, "paged list: 2 items, more=%v, count=%d", l.More, l.Count)
	l, _ = kv.Get(ctx, prefix+"/pods/", clientv3.WithPrefix(), clientv3.WithCountOnly())
	check(l.Count == 6, "count only = %d", l.Count)
	// delete with precondition
	d, _ := kv.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", r2)).
		Then(clientv3.OpDelete(key)).Else(clientv3.OpGet(key)).Commit()
	check(d.Succeeded, "delete with matching revision")
	g, _ = kv.Get(ctx, key)
	check(len(g.Kvs) == 0, "deleted key is gone")

	// watch saw: create, update, 5 creates, delete (services excluded)
	var got []string
	timeout := time.After(3 * time.Second)
loop:
	for len(got) < 8 {
		select {
		case wr := <-w:
			for _, e := range wr.Events {
				s := fmt.Sprintf("%s %s", e.Type, e.Kv.Key)
				if e.Type == clientv3.EventTypeDelete {
					s += " prev=" + string(e.PrevKv.Value)
				}
				got = append(got, s)
			}
		case <-timeout:
			break loop
		}
	}
	check(len(got) == 8, "watch delivered %d events: %v", len(got), got)

	// replay from history
	w2 := c.Watch(ctx, key, clientv3.WithRev(r1), clientv3.WithPrevKV())
	wr := <-w2
	check(len(wr.Events) == 3, "watch from revision %d replays %d events for the key", r1, len(wr.Events))

	// compaction
	cur, _ := kv.Get(ctx, prefix+"/services/a")
	_, err = kv.Compact(ctx, cur.Header.Revision)
	check(err == nil, "compact to %d", cur.Header.Revision)
	_, err = kv.Get(ctx, key, clientv3.WithRev(r1))
	check(err != nil, "read below compaction fails: %v", err)
	l, _ = kv.Get(ctx, prefix+"/pods/", clientv3.WithPrefix())
	check(len(l.Kvs) == 5, "live data survives compaction (%d pods)", len(l.Kvs))
	fmt.Println("SMOKE PASS")
}
