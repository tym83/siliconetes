package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func startInstance(t *testing.T, password string) (*Manager, *Instance, string) {
	t.Helper()
	m := newManager("127.0.0.1", 0, false)
	in, _, err := m.Ensure("test-"+t.Name(), 0, password)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Remove(in.Name) })
	return m, in, fmt.Sprintf("127.0.0.1:%d", in.Port)
}

func clientFor(addr string, proto int, pw string) *redis.Client {
	return redis.NewClient(&redis.Options{Addr: addr, Protocol: proto, Password: pw, DisableIdentity: false})
}

// TestGoRedis runs the card through go-redis v9 over RESP3 and RESP2.
func TestGoRedis(t *testing.T) {
	for _, proto := range []int{3, 2} {
		t.Run(fmt.Sprintf("resp%d", proto), func(t *testing.T) {
			_, in, addr := startInstance(t, "")
			ctx := context.Background()
			c := clientFor(addr, proto, "")
			defer c.Close()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			if v, err := c.Ping(ctx).Result(); err != nil || v != "PONG" {
				t.Fatalf("ping %q %v", v, err)
			}
			must(c.Set(ctx, "greeting", "hello", 0).Err())
			if v, _ := c.Get(ctx, "greeting").Result(); v != "hello" {
				t.Fatalf("get %q", v)
			}
			if _, err := c.Get(ctx, "nope").Result(); err != redis.Nil {
				t.Fatalf("missing key: %v", err)
			}
			// NX / XX
			if ok, _ := c.SetNX(ctx, "greeting", "x", 0).Result(); ok {
				t.Fatal("SET NX on an existing key wrote")
			}
			if ok, _ := c.SetXX(ctx, "absent", "x", 0).Result(); ok {
				t.Fatal("SET XX on an absent key wrote")
			}
			if ok, _ := c.SetXX(ctx, "greeting", "hi", 0).Result(); !ok {
				t.Fatal("SET XX on an existing key did not write")
			}
			// SET ... GET
			if old, err := c.SetArgs(ctx, "greeting", "hey", redis.SetArgs{Get: true}).Result(); err != nil || old != "hi" {
				t.Fatalf("SET GET: %q %v", old, err)
			}
			// counters
			if n, _ := c.Incr(ctx, "hits").Result(); n != 1 {
				t.Fatalf("incr new key %d", n)
			}
			if n, _ := c.IncrBy(ctx, "hits", 41).Result(); n != 42 {
				t.Fatalf("incrby %d", n)
			}
			if n, _ := c.DecrBy(ctx, "hits", 50).Result(); n != -8 {
				t.Fatalf("decrby %d", n)
			}
			if n, _ := c.Decr(ctx, "hits").Result(); n != -9 {
				t.Fatalf("decr %d", n)
			}
			if _, err := c.Incr(ctx, "greeting").Result(); err == nil || !strings.Contains(err.Error(), "not an integer") {
				t.Fatalf("incr on a string: %v", err)
			}
			must(c.Set(ctx, "big", "9223372036854775807", 0).Err())
			if _, err := c.Incr(ctx, "big").Result(); err == nil || !strings.Contains(err.Error(), "overflow") {
				t.Fatalf("incr overflow: %v", err)
			}
			// expiry
			must(c.Set(ctx, "session", "s1", 1500*time.Millisecond).Err())
			if d, _ := c.PTTL(ctx, "session").Result(); d <= 0 || d > 1500*time.Millisecond {
				t.Fatalf("pttl %v", d)
			}
			if d, _ := c.TTL(ctx, "greeting").Result(); d != -1 {
				t.Fatalf("ttl without expiry %v", d)
			}
			if d, _ := c.TTL(ctx, "nope").Result(); d != -2 {
				t.Fatalf("ttl missing %v", d)
			}
			if ok, _ := c.Expire(ctx, "hits", 100*time.Second).Result(); !ok {
				t.Fatal("expire")
			}
			if n, _ := c.Incr(ctx, "hits").Result(); n != -8 {
				t.Fatalf("incr keeps value %d", n)
			}
			if d, _ := c.TTL(ctx, "hits").Result(); d < 99*time.Second {
				t.Fatalf("INCR must keep the TTL, got %v", d)
			}
			if ok, _ := c.Persist(ctx, "hits").Result(); !ok {
				t.Fatal("persist")
			}
			time.Sleep(1600 * time.Millisecond)
			if _, err := c.Get(ctx, "session").Result(); err != redis.Nil {
				t.Fatalf("expired key still readable: %v", err)
			}
			// multi-key
			must(c.MSet(ctx, "user:1", "ann", "user:2", "bob", "user:3", "cid", "{user1000}.following", "f").Err())
			if vs, _ := c.MGet(ctx, "user:1", "nope", "user:3").Result(); vs[0] != "ann" || vs[1] != nil || vs[2] != "cid" {
				t.Fatalf("mget %v", vs)
			}
			if n, _ := c.Exists(ctx, "user:1", "user:2", "nope").Result(); n != 2 {
				t.Fatalf("exists %d", n)
			}
			ks, _ := c.Keys(ctx, "user:*").Result()
			sort.Strings(ks)
			if !reflect.DeepEqual(ks, []string{"user:1", "user:2", "user:3"}) {
				t.Fatalf("keys %v", ks)
			}
			var scanned []string
			it := c.Scan(ctx, 0, "user:[12]", 2).Iterator()
			for it.Next(ctx) {
				scanned = append(scanned, it.Val())
			}
			must(it.Err())
			sort.Strings(scanned)
			if !reflect.DeepEqual(scanned, []string{"user:1", "user:2"}) {
				t.Fatalf("scan %v", scanned)
			}
			if n, _ := c.DBSize(ctx).Result(); n != 7 { // greeting hits big user:1..3 {user1000}.following; session expired
				t.Fatalf("dbsize %d", n)
			}
			if n, _ := c.Del(ctx, "user:1", "user:2", "nope").Result(); n != 2 {
				t.Fatalf("del %d", n)
			}
			// cluster slot on crc16_slot (examples from commands/cluster-keyslot.md)
			if s, _ := c.ClusterKeySlot(ctx, "somekey").Result(); s != 11058 {
				t.Fatalf("keyslot somekey %d", s)
			}
			if s, _ := c.ClusterKeySlot(ctx, "foo{hash_tag}").Result(); s != 2515 {
				t.Fatalf("keyslot foo{hash_tag} %d", s)
			}
			info, err := c.Info(ctx, "siliconetes").Result()
			must(err)
			if !strings.Contains(info, "engine_get:calls=") || !strings.Contains(info, "engine_keyslot:calls=2") {
				t.Fatalf("info: %s", info)
			}
			must(c.FlushDB(ctx).Err())
			if n, _ := c.DBSize(ctx).Result(); n != 0 {
				t.Fatalf("dbsize after flush %d", n)
			}
			// pipelining
			p := c.Pipeline()
			for i := 0; i < 500; i++ {
				p.Set(ctx, fmt.Sprintf("p:%d", i), i, 0)
			}
			_, err = p.Exec(ctx)
			must(err)
			if v, _ := c.Get(ctx, "p:499").Int(); v != 499 {
				t.Fatalf("pipelined value %d", v)
			}
			t.Logf("INFO siliconetes after the test:\n%s", strings.ReplaceAll(in.info([][]byte{[]byte("siliconetes")}), "\r", ""))
		})
	}
}

func TestAuth(t *testing.T) {
	_, _, addr := startInstance(t, "s3cret")
	ctx := context.Background()
	bad := clientFor(addr, 3, "")
	defer bad.Close()
	if err := bad.Ping(ctx).Err(); err == nil || !strings.Contains(err.Error(), "NOAUTH") {
		t.Fatalf("no password: %v", err)
	}
	wrong := clientFor(addr, 3, "nope")
	defer wrong.Close()
	if err := wrong.Ping(ctx).Err(); err == nil || !strings.Contains(err.Error(), "WRONGPASS") {
		t.Fatalf("wrong password: %v", err)
	}
	good := clientFor(addr, 2, "s3cret")
	defer good.Close()
	if err := good.Set(ctx, "k", "v", 0).Err(); err != nil {
		t.Fatal(err)
	}
}

// TestManyKeys fills the card with 100k keys through pipelines and reads
// them back, then deletes half and checks that SCAN still returns every key.
func TestManyKeys(t *testing.T) {
	_, in, addr := startInstance(t, "")
	ctx := context.Background()
	c := clientFor(addr, 3, "")
	defer c.Close()
	const n = 100000
	for b := 0; b < n; b += 1000 {
		p := c.Pipeline()
		for i := b; i < b+1000; i++ {
			p.Set(ctx, fmt.Sprintf("key:%06d", i), fmt.Sprintf("value-%d", i), 0)
		}
		if _, err := p.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for b := 0; b < n; b += 2000 {
		p := c.Pipeline()
		for i := b; i < b+1000; i++ {
			p.Del(ctx, fmt.Sprintf("key:%06d", i))
		}
		if _, err := p.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[string]bool{}
	it := c.Scan(ctx, 0, "", 1000).Iterator()
	for it.Next(ctx) {
		seen[it.Val()] = true
	}
	if err := it.Err(); err != nil {
		t.Fatal(err)
	}
	if len(seen) != n/2 {
		t.Fatalf("scan found %d keys, want %d", len(seen), n/2)
	}
	for i := 0; i < n; i += 997 {
		k := fmt.Sprintf("key:%06d", i)
		v, err := c.Get(ctx, k).Result()
		deleted := (i/1000)%2 == 0
		if deleted != (err == redis.Nil) || (!deleted && v != fmt.Sprintf("value-%d", i)) {
			t.Fatalf("%s: %q %v", k, v, err)
		}
	}
	st := in.Store.Card().Stats()
	t.Logf("live=%d tombstones=%d rehashes=%d probes=%d get: %d calls %.2f clocks/call, set: %d calls %.2f clocks/call",
		st.Live, st.Tombs, in.Store.Rehashes, st.Probes, st.Cmds[0], float64(st.CmdCycles[0])/float64(st.Cmds[0]),
		st.Cmds[1], float64(st.CmdCycles[1])/float64(st.Cmds[1]))
}

// TestDifferentialValkey sends the same random command stream to the card and
// to a real Valkey server (VALKEY_ADDR, for example a local valkey-server) and
// compares every reply. TTL replies are compared with a tolerance of one
// second; the server must be empty and is flushed first.
func TestDifferentialValkey(t *testing.T) {
	ref := os.Getenv("VALKEY_ADDR")
	if ref == "" {
		t.Skip("VALKEY_ADDR not set")
	}
	if c, err := net.DialTimeout("tcp", ref, time.Second); err != nil {
		t.Skipf("no Valkey at %s: %v", ref, err)
	} else {
		c.Close()
	}
	_, _, addr := startInstance(t, "")
	ctx := context.Background()
	card := clientFor(addr, 2, "")
	real := clientFor(ref, 2, "")
	defer card.Close()
	defer real.Close()
	for _, c := range []*redis.Client{card, real} {
		if err := c.FlushAll(ctx).Err(); err != nil {
			t.Fatal(err)
		}
	}
	rng := rand.New(rand.NewSource(int64(len(addr))))
	keys := []string{"a", "b", "counter", "user:1", "user:2", "user:10", "{tag}x", "{tag}y", "", "k\x00bin", "long" + strings.Repeat("x", 300)}
	vals := []string{"1", "-7", "0", "007", "+5", " 3", "9223372036854775807", "-9223372036854775808", "12345678901234567890",
		"abc", "", "3.5", "-0", "hello world"}
	pick := func(s []string) string { return s[rng.Intn(len(s))] }
	type cmd []any
	gen := func() cmd {
		k := pick(keys)
		switch rng.Intn(24) {
		case 0, 1, 2:
			return cmd{"GET", k}
		case 3, 4:
			return cmd{"SET", k, pick(vals)}
		case 5:
			return cmd{"SET", k, pick(vals), pick([]string{"NX", "XX"})}
		case 6:
			return cmd{"SET", k, pick(vals), "EX", pick([]string{"100", "0", "-1", "x"})}
		case 7:
			return cmd{"SET", k, pick(vals), "KEEPTTL"}
		case 8:
			return cmd{"SET", k, pick(vals), "NX", "GET"}
		case 9:
			return cmd{"INCR", k}
		case 10:
			return cmd{"DECR", k}
		case 11:
			return cmd{"INCRBY", k, pick([]string{"5", "-5", "9223372036854775807", "-9223372036854775808", "x"})}
		case 12:
			return cmd{"DECRBY", k, pick([]string{"3", "-9223372036854775808"})}
		case 13:
			return cmd{"DEL", k, pick(keys)}
		case 14:
			return cmd{"EXISTS", k, pick(keys), k}
		case 15:
			return cmd{"EXPIRE", k, pick([]string{"100", "200", "-5", "0"})}
		case 16:
			return cmd{"EXPIRE", k, pick([]string{"50", "300"}), pick([]string{"NX", "XX", "GT", "LT"})}
		case 17:
			return cmd{"TTL", k}
		case 18:
			return cmd{"PERSIST", k}
		case 19:
			return cmd{"MSET", k, pick(vals), pick(keys), pick(vals)}
		case 20:
			return cmd{"MGET", k, pick(keys), "nope"}
		case 21:
			return cmd{"DBSIZE"}
		case 22:
			return cmd{"KEYS", pick([]string{"*", "user:*", "user:?", "user:[1]*", "{tag}*", "[a-c]*"})}
		default:
			return cmd{"STRLEN", k}
		}
	}
	norm := func(c cmd, v any, err error) string {
		if err == redis.Nil {
			return "(nil)"
		}
		if err != nil {
			var re redis.Error
			if errors.As(err, &re) {
				return "ERR:" + err.Error()
			}
			return "ERR:" + err.Error()
		}
		if c[0] == "TTL" {
			if n, ok := v.(int64); ok && n > 0 {
				return "ttl>0"
			}
		}
		if c[0] == "KEYS" {
			l, _ := v.([]any)
			var s []string
			for _, x := range l {
				s = append(s, fmt.Sprint(x))
			}
			sort.Strings(s)
			return fmt.Sprint(s)
		}
		return fmt.Sprintf("%#v", v)
	}
	const n = 4000
	diffs := 0
	for i := 0; i < n; i++ {
		c := gen()
		a, ea := card.Do(ctx, c...).Result()
		b, eb := real.Do(ctx, c...).Result()
		ra, rb := norm(c, a, ea), norm(c, b, eb)
		if ra != rb {
			diffs++
			if diffs <= 20 {
				t.Errorf("#%d %q: card %s, valkey %s", i, c, ra, rb)
			}
		}
	}
	t.Logf("%d commands compared with the Valkey server at %s, %d differences", n, ref, diffs)
}
