// Package boot binds the Verilated boot sequencer (rtl/boot) and builds the NVM image it measures.
package boot

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/boot -L${SRCDIR}/../../emu/chip -lboot -lchip -lstdc++ -lm -lpthread
#include <stdlib.h>
#include "../../emu/boot/boot.h"
*/
import "C"

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"unsafe"
)

// Result codes of Run.
const (
	Running = C.BOOT_RUNNING
	Replay  = C.BOOT_REPLAY
	Serving = C.BOOT_SERVING
	Halted  = C.BOOT_HALTED
)

// StepNames maps boot_step values to names (rtl/boot/README.md).
var StepNames = map[uint32]string{0: "POWER", 1: "IO", 2: "MEM", 3: "BIST", 4: "MEASURE", 5: "REPLAY", 6: "CPU", 7: "SERVING", 15: "HALTED"}

// ErrNames maps boot_err values to causes.
var ErrNames = map[uint32]string{1: "BIST FAIL", 2: "NVM NONE", 3: "IMAGE BAD", 4: "NVM TIMEOUT", 5: "HASH BAD", 6: "REPLAY FAIL", 7: "REPLAY TIMEOUT", 8: "SIG BAD"}

// Seq is one emulated boot sequencer.
type Seq struct{ b *C.boot_t }

// Step is a boot step with the cycle it was entered.
type Step struct {
	Cycle uint64
	Step  uint32
}

// Words packs bytes into big-endian 32-bit words, zero-padded.
func Words(p []byte) []uint32 {
	for len(p)%4 != 0 {
		p = append(p, 0)
	}
	w := make([]uint32, len(p)/4)
	for i := range w {
		w[i] = binary.BigEndian.Uint32(p[4*i:])
	}
	return w
}

// Image builds the NVM image: magic KSB1, {firmware words, bundle words}, firmware, bundle, and the LMS
// signature of Reference(firmware, bundle) (627 words).
func Image(firmware, bundle, sig []byte) ([]uint32, error) {
	fw, bd := Words(firmware), Words(bundle)
	if len(fw) > 0xffff || len(bd) > 0xffff || 2+len(fw)+len(bd) > 0xffff {
		return nil, fmt.Errorf("image too large: %d + %d words", len(fw), len(bd))
	}
	img := []uint32{0x4B534231, uint32(len(fw))<<16 | uint32(len(bd))}
	img = append(img, fw...)
	img = append(img, bd...)
	return append(img, Words(sig)...), nil
}

// Reference computes the digest that is fused into OTP: SHA-256 over the firmware and bundle words.
func Reference(firmware, bundle []byte) [32]byte {
	var msg []byte
	for _, w := range append(Words(firmware), Words(bundle)...) {
		msg = binary.BigEndian.AppendUint32(msg, w)
	}
	return sha256.Sum256(msg)
}

// New powers on a sequencer with the given NVM image and fuses (the LMS public key: root and I).
func New(img []uint32, nvmPresent bool, nvmLat uint32, root [32]byte, pkI [16]byte, blankOK bool, sramFault int32) *Seq {
	var p *C.uint32_t
	if len(img) > 0 {
		p = (*C.uint32_t)(unsafe.Pointer(&img[0]))
	}
	return &Seq{b: C.boot_new(p, C.uint32_t(len(img)), b2i(nvmPresent), C.uint32_t(nvmLat),
		(*C.uint8_t)(unsafe.Pointer(&root[0])), (*C.uint8_t)(unsafe.Pointer(&pkI[0])), b2i(blankOK), C.int32_t(sramFault))}
}

func b2i(v bool) C.int {
	if v {
		return 1
	}
	return 0
}

// Run advances the clock until a replay request, serving, halt, or maxCycles.
func (s *Seq) Run(maxCycles uint64) int { return int(C.boot_run(s.b, C.uint64_t(maxCycles))) }

// ReplayDone reports the object store replay result and its duration in cycles.
func (s *Seq) ReplayDone(cycles uint64, failed bool) {
	C.boot_replay_done(s.b, C.uint64_t(cycles), b2i(failed))
}

// Cycles is the sequencer cycle count since power-on reset.
func (s *Seq) Cycles() uint64 { return uint64(C.boot_cycles(s.b)) }

// Err is boot_err.
func (s *Seq) Err() uint32 { return uint32(C.boot_err(s.b)) }

// SigErr is the lms_verify error code (0 none, 1 LMOTS type, 2 LMS type, 3 q out of range, 4 root mismatch).
func (s *Seq) SigErr() uint32 { return uint32(C.boot_sig_err(s.b)) }

// SigBlocks is the number of SHA-256 blocks the signature check compressed.
func (s *Seq) SigBlocks() uint32 { return uint32(C.boot_sig_blocks(s.b)) }

// Blank reports whether the sequencer asked for a blank-machine start (no storage).
func (s *Seq) Blank() bool { return C.boot_replay_blank(s.b) != 0 }

// Digest is the measured digest (meas_digest).
func (s *Seq) Digest() [32]byte {
	var d [32]byte
	C.boot_digest(s.b, (*C.uint8_t)(unsafe.Pointer(&d[0])))
	return d
}

// Console returns the bytes the sequencer sent to the console UART.
func (s *Seq) Console() string {
	buf := make([]byte, 4096)
	n := C.boot_console(s.b, (*C.char)(unsafe.Pointer(&buf[0])), C.uint32_t(len(buf)))
	return string(buf[:n])
}

// Steps returns the boot steps with their entry cycles.
func (s *Seq) Steps() []Step {
	out := make([]C.boot_step_t, 32)
	n := C.boot_steps(s.b, &out[0], C.uint32_t(len(out)))
	st := make([]Step, n)
	for i := range st {
		st[i] = Step{Cycle: uint64(out[i].cycle), Step: uint32(out[i].step)}
	}
	return st
}

// TraceOpen starts a VCD trace of the sequencer.
func (s *Seq) TraceOpen(path string) error {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	if C.boot_trace_open(s.b, cs) != 0 {
		return fmt.Errorf("cannot open %s", path)
	}
	return nil
}

// Free releases the model.
func (s *Seq) Free() { C.boot_free(s.b) }
