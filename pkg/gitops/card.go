// Package gitops binds the emulated GitOps card: SHA-1 for git object verification, the YAML
// lexer and the reconcile engine, all Verilated RTL.
package gitops

/*
#cgo CXXFLAGS: -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/../../emu/gitops -lgitops ${SRCDIR}/../../emu/gitops/sha1/Vsha1_core__ALL.a ${SRCDIR}/../../emu/gitops/yaml/Vyaml_lexer__ALL.a ${SRCDIR}/../../emu/gitops/recon/Vreconciler__ALL.a -L${SRCDIR}/../../emu/chip -lchip -lstdc++ -lm -lpthread
#include "../../emu/gitops/gitops.h"
*/
import "C"

import (
	"sync"
	"unsafe"
)

// Token types of the YAML lexer (rtl/yaml/README.md).
const (
	TIndent   = 1
	TDedent   = 2
	TNewline  = 3
	TDocStart = 4
	TSeqItem  = 5
	TScalar   = 6
	TKey      = 7
	TLBrace   = 8
	TRBrace   = 9
	TLBrack   = 0xA
	TRBrack   = 0xB
	TComma    = 0xC
	TComment  = 0xD
	TUnsup    = 0xE
	TEOF      = 0xF
)

// Reconciler action opcodes.
const (
	ActCreate = 1
	ActUpdate = 2
	ActScale  = 3
	ActDelete = 4
)

// Token is one lexer token.
type Token struct {
	Type, Style uint8
	Off, Len    uint32
}

// Action is one reconciler action.
type Action struct {
	Op             uint8
	Key, Spec, Arg uint32
}

// Card is one GitOps card; its blocks are used by one caller at a time.
type Card struct {
	mu sync.Mutex
	g  *C.gcard_t
}

// New powers on a card.
func New() *Card { return &Card{g: C.gcard_new()} }

// Entries is the reconciler table size.
func Entries() int { return int(C.gcard_recon_entries()) }

// SHA1 hashes msg in the SHA-1 core and returns the digest and the core cycles.
func (c *Card) SHA1(msg []byte) ([20]byte, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var d [20]byte
	var p *C.uint8_t
	if len(msg) > 0 {
		p = (*C.uint8_t)(unsafe.Pointer(&msg[0]))
	}
	cyc := C.gcard_sha1(c.g, p, C.uint64_t(len(msg)), (*C.uint8_t)(unsafe.Pointer(&d[0])))
	return d, uint64(cyc)
}

// Lex tokenizes a YAML stream in the lexer block.
func (c *Card) Lex(buf []byte) ([]Token, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(buf) == 0 {
		return []Token{{Type: TEOF}}, 0
	}
	out := make([]C.gtok_t, len(buf)*2+16)
	var cyc C.uint64_t
	n := C.gcard_lex(c.g, (*C.uint8_t)(unsafe.Pointer(&buf[0])), C.uint32_t(len(buf)), &out[0], C.uint32_t(len(out)), &cyc)
	toks := make([]Token, n)
	for i := range toks {
		toks[i] = Token{Type: uint8(out[i]._type), Style: uint8(out[i].style), Off: uint32(out[i].off), Len: uint32(out[i].len)}
	}
	return toks, uint64(cyc)
}

// Entry is a reconciler table row.
type Entry struct {
	Key, Spec, Rep uint32
}

// Reconcile loads the desired and observed tables, runs one pass and returns the actions.
func (c *Card) Reconcile(desired, observed []Entry) ([]Action, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := Entries()
	for tbl, rows := range [][]Entry{desired, observed} {
		for i := 0; i < n; i++ {
			if i < len(rows) {
				r := rows[i]
				C.gcard_recon_write(c.g, C.int(tbl), C.uint32_t(i), 1, C.uint32_t(r.Key), C.uint32_t(r.Spec), C.uint32_t(r.Rep))
			} else {
				C.gcard_recon_write(c.g, C.int(tbl), C.uint32_t(i), 0, 0, 0, 0)
			}
		}
	}
	out := make([]C.gact_t, 4*n)
	var cyc C.uint64_t
	k := C.gcard_recon_pass(c.g, &out[0], C.uint32_t(len(out)), &cyc)
	acts := make([]Action, k)
	for i := range acts {
		acts[i] = Action{Op: uint8(out[i].op), Key: uint32(out[i].key), Spec: uint32(out[i].spec), Arg: uint32(out[i].arg)}
	}
	return acts, uint64(cyc)
}
