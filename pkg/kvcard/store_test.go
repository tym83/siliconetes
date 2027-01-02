package kvcard

import (
	"bytes"
	"fmt"
	"testing"
)

// TestKeySlot checks crc16_slot against the Redis Cluster specification:
// CRC16 check value 0x31C3 (Valkey src/crc16.c:44), the CLUSTER KEYSLOT
// examples of valkey-doc commands/cluster-keyslot.md and the hash tag rules of
// topics/cluster-spec.md.
func TestKeySlot(t *testing.T) {
	c := New(1)
	defer c.Close()
	slot, crc, tag, cyc := c.KeySlot([]byte("123456789"))
	if crc != 0x31C3 || slot != 0x31C3&0x3FFF || tag {
		t.Fatalf("123456789: slot %d crc %04x tag %v", slot, crc, tag)
	}
	t.Logf("crc16(\"123456789\")=%04x slot=%d in %d clocks", crc, slot, cyc)
	for _, tc := range []struct {
		key  string
		slot uint16
	}{{"somekey", 11058}, {"foo{hash_tag}", 2515}, {"bar{hash_tag}", 2515}} {
		if s, _, _, _ := c.KeySlot([]byte(tc.key)); s != tc.slot {
			t.Fatalf("%s: slot %d, want %d", tc.key, s, tc.slot)
		}
	}
	same := func(a, b string) bool {
		x, _, _, _ := c.KeySlot([]byte(a))
		y, _, _, _ := c.KeySlot([]byte(b))
		return x == y
	}
	if !same("{user1000}.following", "{user1000}.followers") || !same("{user1000}.following", "user1000") {
		t.Fatal("{user1000} keys must share the slot of user1000")
	}
	if !same("foo{{bar}}zap", "{bar") || !same("foo{bar}{zap}", "bar") {
		t.Fatal("hash tag stops at the first '}' after the first '{'")
	}
	if s, cr, tg, _ := c.KeySlot([]byte("foo{}{bar}")); tg || s != cr&0x3FFF {
		t.Fatal("foo{}{bar} must hash the whole key")
	}
	if s, _, _, _ := c.KeySlot(nil); s != 0 {
		t.Fatalf("empty key: slot %d", s)
	}
}

func TestString2ll(t *testing.T) {
	ok := map[string]int64{"0": 0, "7": 7, "-1": -1, "10": 10, "9223372036854775807": 9223372036854775807,
		"-9223372036854775808": -9223372036854775808}
	for s, v := range ok {
		if got, k := String2ll([]byte(s)); !k || got != v {
			t.Fatalf("%q: %d %v", s, got, k)
		}
	}
	for _, s := range []string{"", "-", "+1", "01", "-0", " 1", "1 ", "1.0", "9223372036854775808",
		"-9223372036854775809", "123456789012345678901", "abc"} {
		if _, k := String2ll([]byte(s)); k {
			t.Fatalf("%q accepted", s)
		}
	}
}

func TestKeyLimits(t *testing.T) {
	s := NewStore(New(2))
	defer s.Card().Close()
	k := bytes.Repeat([]byte("k"), MaxKey)
	if _, _, _, err := s.Set(k, []byte("v"), SetOpts{}); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.Get(k); !ok || string(v) != "v" {
		t.Fatal("4096-byte key")
	}
	if _, _, _, err := s.Set(append(k, 'x'), []byte("v"), SetOpts{}); err != ErrKeyLong {
		t.Fatalf("4097-byte key: %v", err)
	}
	if _, _, _, err := s.Set(nil, []byte("empty key"), SetOpts{}); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.Get([]byte{}); !ok || string(v) != "empty key" {
		t.Fatal("empty key")
	}
}

// TestRehash fills part of the table, deletes most of it so that tombstones
// pile up, and checks that the firmware rebuild clears them and keeps every
// live key and value.
func TestRehash(t *testing.T) {
	s := NewStore(New(3))
	defer s.Card().Close()
	s.MaxLoad = 0.05 // rebuild above 13107 used slots
	live := map[string]string{}
	for i := 0; i < 12000; i++ {
		k, v := fmt.Sprintf("k%d", i), fmt.Sprintf("v%d", i)
		if _, _, _, err := s.Set([]byte(k), []byte(v), SetOpts{}); err != nil {
			t.Fatal(err)
		}
		live[k] = v
	}
	for i := 0; i < 9000; i++ {
		k := fmt.Sprintf("k%d", i)
		s.Del([]byte(k))
		delete(live, k)
	}
	for i := 0; i < 3000; i++ {
		k := fmt.Sprintf("n%d", i)
		if _, err := s.IncrBy([]byte(k), int64(i)); err != nil {
			t.Fatal(err)
		}
		live[k] = fmt.Sprint(i)
	}
	st := s.Card().Stats()
	if s.Rehashes == 0 {
		t.Fatalf("no rehash: live %d tombs %d", st.Live, st.Tombs)
	}
	for k, v := range live {
		got, ok, err := s.Get([]byte(k))
		if err != nil || !ok || string(got) != v {
			t.Fatalf("%s: %q %v %v", k, got, ok, err)
		}
	}
	if int(st.Live) != len(live) {
		t.Fatalf("live %d, want %d", st.Live, len(live))
	}
	t.Logf("rehashes=%d live=%d tombstones=%d", s.Rehashes, st.Live, st.Tombs)
}
