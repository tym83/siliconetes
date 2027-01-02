// Command ectl lists keys on the chip through the etcd v3 API: ectl <endpoint> <prefix> [rev]
//
//	ectl <endpoint> put <key> <value> [ttl-seconds]   creates a key, with a lease if a TTL is given
//	ectl <endpoint> get <key>                         prints the value and revisions of one key
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

func main() {
	c, err := clientv3.New(clientv3.Config{Endpoints: []string{os.Args[1]}, DialTimeout: 5 * time.Second})
	if err != nil {
		panic(err)
	}
	defer c.Close()
	if len(os.Args) > 3 && (os.Args[2] == "put" || os.Args[2] == "get") {
		kv(c, os.Args[2], os.Args[3:])
		return
	}
	opts := []clientv3.OpOption{clientv3.WithPrefix(), clientv3.WithKeysOnly()}
	if len(os.Args) > 3 {
		r, _ := strconv.ParseInt(os.Args[3], 10, 64)
		opts = append(opts, clientv3.WithRev(r))
	}
	resp, err := c.Get(context.Background(), os.Args[2], opts...)
	if err != nil {
		fmt.Println("error:", err)
		os.Exit(1)
	}
	fmt.Printf("header rev %d, %d keys\n", resp.Header.Revision, len(resp.Kvs))
	for i, kv := range resp.Kvs {
		if i < 5 || i >= len(resp.Kvs)-2 {
			fmt.Printf("  %s mod=%d create=%d\n", kv.Key, kv.ModRevision, kv.CreateRevision)
		}
	}
}

func kv(c *clientv3.Client, op string, args []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	switch op {
	case "put":
		if len(args) < 2 {
			fmt.Println("usage: ectl <endpoint> put <key> <value> [ttl]")
			os.Exit(2)
		}
		var opts []clientv3.OpOption
		if len(args) > 2 {
			ttl, _ := strconv.ParseInt(args[2], 10, 64)
			l, err := c.Grant(ctx, ttl)
			if err != nil {
				fmt.Println("error:", err)
				os.Exit(1)
			}
			opts = append(opts, clientv3.WithLease(l.ID))
		}
		// the kube-apiserver form of a create (the object store serves no plain Put)
		r, err := c.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(args[0]), "=", 0)).
			Then(clientv3.OpPut(args[0], args[1], opts...)).Commit()
		if err != nil || !r.Succeeded {
			fmt.Println("error: create failed:", err)
			os.Exit(1)
		}
		fmt.Printf("created %s rev %d\n", args[0], r.Header.Revision)
	case "get":
		r, err := c.Get(ctx, args[0])
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
		if len(r.Kvs) == 0 {
			fmt.Printf("%s: not found (header rev %d)\n", args[0], r.Header.Revision)
			os.Exit(3)
		}
		k := r.Kvs[0]
		fmt.Printf("%s = %q mod=%d create=%d lease=%d\n", k.Key, k.Value, k.ModRevision, k.CreateRevision, k.Lease)
	}
}
