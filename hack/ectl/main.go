// Command ectl lists keys on the chip through the etcd v3 API: ectl <endpoint> <prefix> [rev]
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
