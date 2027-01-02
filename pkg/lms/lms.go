// Package lms implements LMS hash-based signatures (RFC 8554) for one parameter set,
// LMS_SHA256_M32_H10 with LMOTS_SHA256_N32_W4: 1024 one-time keys per tree, 2508-byte signatures.
// Private keys follow the pseudorandom derivation of RFC 8554 Appendix A (I, SEED).
//
// The boot sequencer verifies these signatures in hardware (rtl/lms/lms_verify.sv); this package is the
// signing side that the machine vendor or owner runs, and a software verifier used in tests.
package lms

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
)

const (
	LMSType   = 6 // LMS_SHA256_M32_H10
	OTSType   = 3 // LMOTS_SHA256_N32_W4
	H         = 10
	W         = 4
	P         = 67
	ls        = 4
	Leaves    = 1 << H
	SigLen    = 4 + 4 + 32 + 32*P + 4 + 32*H // 2508 bytes, 627 words
	PubLen    = 4 + 4 + 16 + 32
	dPBLC     = 0x8080
	dMESG     = 0x8181
	dLEAF     = 0x8282
	dINTR     = 0x8383
	chainMax  = (1 << W) - 1
	numCoeffs = 32 * 8 / W
)

// Key is a private key: identifier I, seed, and the Merkle tree of public keys (T[1] is the root).
type Key struct {
	I    [16]byte
	Seed [32]byte
	t    [2 * Leaves][32]byte
}

func u32(b []byte, v uint32) []byte { return binary.BigEndian.AppendUint32(b, v) }
func u16(b []byte, v uint16) []byte { return binary.BigEndian.AppendUint16(b, v) }

func coef(s []byte, i int) byte {
	return (s[i*W/8] >> (8 - (W*(i%(8/W)) + W))) & chainMax
}

func checksum(q []byte) []byte {
	var sum uint16
	for i := 0; i < numCoeffs; i++ {
		sum += chainMax - uint16(coef(q, i))
	}
	return u16(nil, sum<<ls)
}

// chain applies hash steps j = from .. to-1 of chain i of leaf q to x.
func chain(I []byte, q uint32, i uint16, x [32]byte, from, to int) [32]byte {
	buf := make([]byte, 0, 16+4+2+1+32)
	for j := from; j < to; j++ {
		buf = append(buf[:0], I...)
		buf = u32(buf, q)
		buf = u16(buf, i)
		buf = append(buf, byte(j))
		buf = append(buf, x[:]...)
		x = sha256.Sum256(buf)
	}
	return x
}

func (k *Key) x(q uint32, i uint16) [32]byte {
	buf := append([]byte{}, k.I[:]...)
	buf = u32(buf, q)
	buf = u16(buf, i)
	buf = append(buf, 0xff)
	buf = append(buf, k.Seed[:]...)
	return sha256.Sum256(buf)
}

// New derives the key pair; building the tree costs 1024 x 67 x 15 hashes.
func New(I [16]byte, seed [32]byte) *Key {
	k := &Key{I: I, Seed: seed}
	for q := uint32(0); q < Leaves; q++ {
		h := sha256.New()
		h.Write(k.I[:])
		h.Write(u32(nil, q))
		h.Write(u16(nil, dPBLC))
		for i := uint16(0); i < P; i++ {
			y := chain(k.I[:], q, i, k.x(q, i), 0, chainMax)
			h.Write(y[:])
		}
		var pub [32]byte
		copy(pub[:], h.Sum(nil))
		r := uint32(Leaves) + q
		k.t[r] = sha256.Sum256(append(u16(u32(append([]byte{}, k.I[:]...), r), dLEAF), pub[:]...))
	}
	for r := uint32(Leaves - 1); r >= 1; r-- {
		b := u16(u32(append([]byte{}, k.I[:]...), r), dINTR)
		b = append(b, k.t[2*r][:]...)
		b = append(b, k.t[2*r+1][:]...)
		k.t[r] = sha256.Sum256(b)
	}
	return k
}

// Root is T[1].
func (k *Key) Root() [32]byte { return k.t[1] }

// Public is u32(LMS type) || u32(OTS type) || I || T[1].
func (k *Key) Public() []byte {
	b := u32(u32(nil, LMSType), OTSType)
	b = append(b, k.I[:]...)
	r := k.Root()
	return append(b, r[:]...)
}

// Sign signs msg with one-time key q. The caller must never use the same q twice.
func (k *Key) Sign(q uint32, msg []byte) ([]byte, error) {
	if q >= Leaves {
		return nil, errors.New("lms: key exhausted")
	}
	cb := append(append([]byte("C"), k.I[:]...), u32(nil, q)...)
	C := sha256.Sum256(append(cb, k.Seed[:]...))
	Q := digestQ(k.I[:], q, C[:], msg)
	qc := append(Q[:], checksum(Q[:])...)
	sig := u32(nil, q)
	sig = u32(sig, OTSType)
	sig = append(sig, C[:]...)
	for i := 0; i < P; i++ {
		y := chain(k.I[:], q, uint16(i), k.x(q, uint16(i)), 0, int(coef(qc, i)))
		sig = append(sig, y[:]...)
	}
	sig = u32(sig, LMSType)
	r := uint32(Leaves) + q
	for l := 0; l < H; l++ {
		sig = append(sig, k.t[r^1][:]...)
		r >>= 1
	}
	return sig, nil
}

func digestQ(I []byte, q uint32, C, msg []byte) [32]byte {
	b := u16(u32(append([]byte{}, I...), q), dMESG)
	b = append(b, C...)
	return sha256.Sum256(append(b, msg...))
}

// Verify checks sig over msg with the public key pub (Public layout).
func Verify(pub, msg, sig []byte) bool {
	if len(pub) != PubLen || len(sig) != SigLen {
		return false
	}
	if binary.BigEndian.Uint32(pub) != LMSType || binary.BigEndian.Uint32(pub[4:]) != OTSType {
		return false
	}
	I, root := pub[8:24], pub[24:56]
	q := binary.BigEndian.Uint32(sig)
	if binary.BigEndian.Uint32(sig[4:]) != OTSType || q >= Leaves {
		return false
	}
	C := sig[8:40]
	o := 40 + 32*P
	if binary.BigEndian.Uint32(sig[o:]) != LMSType {
		return false
	}
	Q := digestQ(I, q, C, msg)
	qc := append(Q[:], checksum(Q[:])...)
	h := sha256.New()
	h.Write(I)
	h.Write(u32(nil, q))
	h.Write(u16(nil, dPBLC))
	for i := 0; i < P; i++ {
		var y [32]byte
		copy(y[:], sig[40+32*i:])
		z := chain(I, q, uint16(i), y, int(coef(qc, i)), chainMax)
		h.Write(z[:])
	}
	kc := h.Sum(nil)
	r := uint32(Leaves) + q
	tmp := sha256.Sum256(append(u16(u32(append([]byte{}, I...), r), dLEAF), kc...))
	for l := 0; l < H; l++ {
		p := sig[o+4+32*l : o+36+32*l]
		b := u16(u32(append([]byte{}, I...), r>>1), dINTR)
		if r&1 == 1 {
			b = append(append(b, p...), tmp[:]...)
		} else {
			b = append(append(b, tmp[:]...), p...)
		}
		tmp = sha256.Sum256(b)
		r >>= 1
	}
	return string(tmp[:]) == string(root)
}
