package lms

import (
	"encoding/hex"
	"testing"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// RFC 8554 Appendix F, test case 2: the top-level tree (H10, W4) derived from SEED and I with the
// procedure of Appendix A must have the published root K.
func TestRFC8554TestCase2Root(t *testing.T) {
	var I [16]byte
	var seed [32]byte
	copy(I[:], mustHex(t, "d08fabd4a2091ff0a8cb4ed834e74534"))
	copy(seed[:], mustHex(t, "558b8966c48ae9cb898b423c83443aae014a72f1b1ab5cc85cf1d892903b5439"))
	k := New(I, seed)
	want := "32a58885cd9ba0431235466bff9651c6c92124404d45fa53cf161c28f1ad5a8e"
	if r := k.Root(); hex.EncodeToString(r[:]) != want {
		t.Fatalf("root %x, want %s", r, want)
	}
	msg := []byte("firmware || bundle")
	for _, q := range []uint32{0, 5, 1023} {
		sig, err := k.Sign(q, msg)
		if err != nil || len(sig) != SigLen {
			t.Fatalf("sign q=%d: %v len %d", q, err, len(sig))
		}
		if !Verify(k.Public(), msg, sig) {
			t.Fatalf("q=%d: own signature does not verify", q)
		}
		bad := append([]byte{}, sig...)
		bad[100] ^= 1
		if Verify(k.Public(), msg, bad) {
			t.Fatalf("q=%d: corrupted signature verifies", q)
		}
		if Verify(k.Public(), []byte("other"), sig) {
			t.Fatalf("q=%d: signature verifies another message", q)
		}
	}
	if _, err := k.Sign(1024, msg); err == nil {
		t.Fatal("q=1024 must be refused")
	}
}
