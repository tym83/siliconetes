// ks-vfu-boot serves the boot controller unit of the kube-silicon machine over vfio-user. Behind
// its registers runs the Verilated boot sequencer (rtl/boot/boot_ctrl.sv with SIG=1: SHA-256
// measurement and LMS signature verification in RTL). The firmware starts it with CMD=POWER_ON,
// relays the object log replay to the object store unit, reports the result with
// CMD=REPLAY_DONE, forwards the sequencer's console bytes to the UART and reads the signed bundle
// through BAR1, a read-only window onto the NVM image.
//
//	ks-vfu-boot -socket /run/ks/boot.sock -image image.nvm -otp machine.otp [-no-nvm] [-otp-blank-ok=false]
package main

import (
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/tym83/siliconetes/pkg/boot"
	"github.com/tym83/siliconetes/pkg/vfu"
)

const (
	cmdPowerOn    = 1
	cmdReplayDone = 2

	regState     = 0x200
	regStep      = 0x204
	regBootErr   = 0x208
	regSigErr    = 0x20c
	regSigBlocks = 0x210
	regBlank     = 0x214
	regNSteps    = 0x218
	regDigest    = 0x220
	regStepSel   = 0x240
	regStepID    = 0x244
	regStepCLo   = 0x248
	regStepCHi   = 0x24c
	regNVM       = 0x250
	regFWWords   = 0x254
	regBDWords   = 0x258

	stRunning = 0
	stReplay  = 1
	stServing = 2
	stHalted  = 3

	nvmWindow = 256 << 10
)

type bootUnit struct {
	u        *vfu.Unit
	img      []uint32
	imgBytes []byte
	nvm      bool
	blankOK  bool
	root     [32]byte
	pkI      [16]byte
	fault    int

	mu      sync.Mutex
	seq     *boot.Seq
	state   uint32
	conSent int
	stepSel uint32
}

func readOTP(path string) (root [32]byte, i [16]byte) {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("otp: %v", err)
	}
	f := strings.Fields(string(data))
	if len(f) != 3 {
		log.Fatalf("otp %s: want '<format> <I> <root>'", path)
	}
	ib, _ := hex.DecodeString(f[1])
	rb, _ := hex.DecodeString(f[2])
	if len(ib) != 16 || len(rb) != 32 {
		log.Fatalf("otp %s: malformed key", path)
	}
	copy(i[:], ib)
	copy(root[:], rb)
	return
}

// run advances the sequencer and publishes its console bytes and state. b.mu is held.
func (b *bootUnit) advance() {
	res := b.seq.Run(50_000_000)
	con := b.seq.Console()
	if len(con) > b.conSent {
		b.u.Console([]byte(con[b.conSent:]))
		for _, line := range strings.Split(strings.TrimRight(con[b.conSent:], "\r\n"), "\n") {
			log.Printf("rtl console: %s", strings.TrimRight(line, "\r"))
		}
		b.conSent = len(con)
	}
	switch res {
	case boot.Replay:
		b.state = stReplay
	case boot.Serving:
		b.state = stServing
	case boot.Halted:
		b.state = stHalted
	default:
		b.state = stRunning
	}
	var sb strings.Builder
	for _, s := range b.seq.Steps() {
		fmt.Fprintf(&sb, " %s@%d", boot.StepNames[s.Step], s.Cycle)
	}
	log.Printf("[rtl cycles] boot_ctrl at cycle %d, steps:%s", b.seq.Cycles(), sb.String())
	if b.state == stHalted {
		log.Printf("[rtl cycles] halted with E%d (%s) at cycle %d, LMS sig_err %d", b.seq.Err(),
			boot.ErrNames[b.seq.Err()], b.seq.Cycles(), b.seq.SigErr())
	}
}

func (b *bootUnit) command(cmd uint32, args [4]uint32, _ [32]uint32) vfu.Result {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch cmd {
	case cmdPowerOn:
		if b.seq != nil {
			b.seq.Free()
		}
		log.Printf("POWER_ON: nvm present %v, %d image words, blank boot fuse %v, sram fault %d", b.nvm,
			len(b.img), b.blankOK, b.fault)
		b.seq = boot.New(b.img, b.nvm, 12, b.root, b.pkI, b.blankOK, int32(b.fault))
		b.conSent = 0
		c0 := b.seq.Cycles()
		b.advance()
		return vfu.Result{Cycles: b.seq.Cycles() - c0}
	case cmdReplayDone:
		if b.seq == nil || b.state != stReplay {
			return vfu.Result{Err: 1}
		}
		cycles := uint64(args[0]) | uint64(args[1])<<32
		log.Printf("REPLAY_DONE: object store replay took %d cycles [rtl cycles], error %d", cycles, args[2])
		c0 := b.seq.Cycles()
		b.seq.ReplayDone(cycles, args[2] != 0)
		b.advance()
		return vfu.Result{Cycles: b.seq.Cycles() - c0}
	}
	return vfu.Result{Err: 2}
}

func (b *bootUnit) readReg(off uint32) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch off {
	case regState:
		return b.state
	case regNVM:
		return b2u(b.nvm)
	case regFWWords, regBDWords:
		if !b.nvm || len(b.img) < 2 {
			return 0
		}
		if off == regFWWords {
			return b.img[1] >> 16
		}
		return b.img[1] & 0xffff
	}
	if b.seq == nil {
		return 0
	}
	steps := b.seq.Steps()
	switch {
	case off == regStep:
		if len(steps) == 0 {
			return 0
		}
		return steps[len(steps)-1].Step
	case off == regBootErr:
		return b.seq.Err()
	case off == regSigErr:
		return b.seq.SigErr()
	case off == regSigBlocks:
		return b.seq.SigBlocks()
	case off == regBlank:
		return b2u(b.seq.Blank())
	case off == regNSteps:
		return uint32(len(steps))
	case off >= regDigest && off < regDigest+32:
		d := b.seq.Digest()
		return binary.BigEndian.Uint32(d[off-regDigest:])
	case off == regStepSel:
		return b.stepSel
	case off == regStepID, off == regStepCLo, off == regStepCHi:
		if int(b.stepSel) >= len(steps) {
			return 0
		}
		s := steps[b.stepSel]
		switch off {
		case regStepID:
			return s.Step
		case regStepCLo:
			return uint32(s.Cycle)
		}
		return uint32(s.Cycle >> 32)
	}
	return 0
}

func b2u(v bool) uint32 {
	if v {
		return 1
	}
	return 0
}

func main() {
	sock := flag.String("socket", "/tmp/ks-boot.sock", "vfio-user socket")
	imgPath := flag.String("image", "image.nvm", "signed NVM image (ks-image sign)")
	otpPath := flag.String("otp", "machine.otp", "OTP fuse file with the LMS public key")
	noNVM := flag.Bool("no-nvm", false, "the machine has no NVM (no image, no object log)")
	blankOK := flag.Bool("otp-blank-ok", true, "fuse: allow a blank-machine boot without NVM")
	fault := flag.Int("sram-fault", -1, "make one object-memory SRAM word stuck at zero (BIST demo)")
	flag.Parse()
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.LUTC)
	log.SetPrefix("ks-vfu-boot: ")

	b := &bootUnit{nvm: !*noNVM, blankOK: *blankOK, fault: *fault}
	b.root, b.pkI = readOTP(*otpPath)
	if b.nvm {
		raw, err := os.ReadFile(*imgPath)
		if err != nil {
			log.Fatalf("image: %v", err)
		}
		b.imgBytes = raw
		for i := 0; i+4 <= len(raw); i += 4 {
			b.img = append(b.img, binary.BigEndian.Uint32(raw[i:]))
		}
	}
	b.u = &vfu.Unit{ID: vfu.DevBoot, Version: 1, Caps: vfu.CapRTL | vfu.CapWindow, Log: log.Printf,
		Ops: vfu.UnitOps{
			Command: b.command,
			ReadReg: b.readReg,
			WriteReg: func(off, v uint32) {
				if off == regStepSel {
					b.mu.Lock()
					b.stepSel = v
					b.mu.Unlock()
				}
			},
			BAR1: vfu.BAR{Size: nvmWindow},
			ReadBAR1: func(off uint64, p []byte) {
				for i := range p {
					o := int(off) + i
					if b.nvm && o < len(b.imgBytes) {
						p[i] = b.imgBytes[o]
					} else {
						p[i] = 0xff
					}
				}
			},
			TotalCycles: func() uint64 {
				b.mu.Lock()
				defer b.mu.Unlock()
				if b.seq == nil {
					return 0
				}
				return b.seq.Cycles()
			},
			Attach: func() { log.Printf("attached: the boot controller is on the bus") },
			Detach: func() { log.Printf("detached") },
		}}
	s := &vfu.Server{Path: *sock, Dev: b.u, Log: log.Printf}
	if err := s.Listen(); err != nil {
		log.Fatal(err)
	}
	log.Printf("boot controller unit %04x:%04x on %s (Verilated boot_ctrl, SIG=1)", vfu.VendorKS, vfu.DevBoot, *sock)
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		<-ch
		s.Close()
		os.Exit(0)
	}()
	log.Fatal(s.Serve())
}
