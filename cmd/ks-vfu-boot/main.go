// ks-vfu-boot serves the boot controller unit of the kube-silicon machine over vfio-user. Behind
// its registers runs the Verilated boot sequencer (rtl/boot/boot_ctrl.sv with SIG=1: SHA-256
// measurement and LMS signature verification in RTL). The firmware starts it with CMD=POWER_ON,
// relays the object log replay to the object store unit, reports the result with
// CMD=REPLAY_DONE, forwards the sequencer's console bytes to the UART and reads the signed bundle
// through BAR1, a read-only window onto the NVM image of the active bank.
//
// The NVM has two banks, A and B. The host stages a signed image into the inactive bank and asks
// for an upgrade through the control socket (-ctl, HTTP over a UNIX socket); the unit raises its
// MSI, and the firmware stops intake, drains the units and issues CMD=SWITCH_BANK, which makes the
// requested bank active and runs the Verilated sequencer on it again, so the new bank is measured
// and its LMS signature verified in RTL before anything from it is used.
//
//	ks-vfu-boot -socket /run/ks/boot.sock -image image.nvm [-image-b image-b.nvm] -otp machine.otp
//	            [-ctl boot-ctl.sock] [-no-nvm] [-otp-blank-ok=false]
//
//	curl --unix-socket boot-ctl.sock -X POST --data-binary @new.nvm localhost/stage?bank=B
//	curl --unix-socket boot-ctl.sock -X POST localhost/upgrade?bank=B
//	curl --unix-socket boot-ctl.sock localhost/status
package main

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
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
	cmdSwitchBank = 3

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
	regBank      = 0x260
	regUpgReq    = 0x264
	regBanks     = 0x268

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
	banks   [2][]byte // NVM banks A and B (nil: empty)
	active  int
	upgReq  uint32 // 0 none, 1 bank A, 2 bank B
}

var bankName = [2]string{"A", "B"}

// load makes bank i the image the sequencer and the BAR1 window see. b.mu is held.
func (b *bootUnit) load(i int) {
	b.active = i
	b.imgBytes = b.banks[i]
	b.img = b.img[:0]
	for k := 0; k+4 <= len(b.imgBytes); k += 4 {
		b.img = append(b.img, binary.BigEndian.Uint32(b.imgBytes[k:]))
	}
}

// start runs a fresh sequencer on the active bank until it requests the replay or stops. b.mu is held.
func (b *bootUnit) start() uint64 {
	if b.seq != nil {
		b.seq.Free()
	}
	b.seq = boot.New(b.img, b.nvm, 12, b.root, b.pkI, b.blankOK, int32(b.fault))
	b.conSent = 0
	c0 := b.seq.Cycles()
	b.advance()
	return b.seq.Cycles() - c0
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
		log.Printf("POWER_ON: nvm present %v, bank %s, %d image words, blank boot fuse %v, sram fault %d", b.nvm,
			bankName[b.active], len(b.img), b.blankOK, b.fault)
		return vfu.Result{Cycles: b.start()}
	case cmdSwitchBank:
		i := int(args[0])
		if !b.nvm || i > 1 || b.banks[i] == nil {
			log.Printf("SWITCH_BANK %d: no such bank", i)
			return vfu.Result{Err: 3}
		}
		log.Printf("SWITCH_BANK: bank %s -> bank %s (%d bytes); the sequencer measures and verifies it in RTL",
			bankName[b.active], bankName[i], len(b.banks[i]))
		b.load(i)
		return vfu.Result{Cycles: b.start()}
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
	case regBank:
		return uint32(b.active)
	case regUpgReq:
		return b.upgReq
	case regBanks:
		var m uint32
		for i, bk := range b.banks {
			if bk != nil && b.nvm {
				m |= 1 << i
			}
		}
		return m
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

// serveCtl is the host's control port of the NVM: stage an image into a bank, request an upgrade
// (the unit raises its MSI and the firmware performs the bank switch) and read the status.
func (b *bootUnit) serveCtl(path string) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		log.Fatalf("ctl: %v", err)
	}
	bank := func(r *http.Request) (int, bool) {
		switch r.URL.Query().Get("bank") {
		case "A", "a":
			return 0, true
		case "B", "b":
			return 1, true
		}
		return 0, false
	}
	m := http.NewServeMux()
	m.HandleFunc("/stage", func(w http.ResponseWriter, r *http.Request) {
		i, ok := bank(r)
		data, err := io.ReadAll(io.LimitReader(r.Body, nvmWindow+1))
		if !ok || err != nil || len(data) == 0 || len(data) > nvmWindow {
			http.Error(w, "want POST /stage?bank=A|B with an image of at most 256 KiB", 400)
			return
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if i == b.active {
			http.Error(w, "bank "+bankName[i]+" is active; stage into the other bank", 409)
			return
		}
		b.banks[i] = data
		log.Printf("ctl: staged %d bytes into bank %s", len(data), bankName[i])
		fmt.Fprintf(w, "staged %d bytes into bank %s\n", len(data), bankName[i])
	})
	m.HandleFunc("/upgrade", func(w http.ResponseWriter, r *http.Request) {
		i, ok := bank(r)
		if !ok {
			http.Error(w, "want POST /upgrade?bank=A|B", 400)
			return
		}
		b.mu.Lock()
		if b.banks[i] == nil {
			b.mu.Unlock()
			http.Error(w, "bank "+bankName[i]+" is empty", 409)
			return
		}
		b.upgReq = uint32(i + 1)
		b.mu.Unlock()
		sent := b.u.Interrupt()
		log.Printf("ctl: upgrade to bank %s requested, MSI sent %v", bankName[i], sent)
		fmt.Fprintf(w, "upgrade to bank %s requested (MSI sent: %v)\n", bankName[i], sent)
	})
	m.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		st := map[string]any{"active_bank": bankName[b.active], "state": []string{"running", "replay", "serving", "halted"}[b.state],
			"bank_a_bytes": len(b.banks[0]), "bank_b_bytes": len(b.banks[1]), "msi_sent": b.u.MSIs()}
		if b.seq != nil {
			st["boot_err"], st["sig_err"], st["rtl_cycles"] = b.seq.Err(), b.seq.SigErr(), b.seq.Cycles()
		}
		b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
	log.Printf("ctl: NVM control port on %s", path)
	go func() { _ = http.Serve(ln, m) }()
}

func b2u(v bool) uint32 {
	if v {
		return 1
	}
	return 0
}

func main() {
	sock := flag.String("socket", "/tmp/ks-boot.sock", "vfio-user socket")
	imgPath := flag.String("image", "image.nvm", "signed NVM image in bank A (ks-image sign)")
	imgB := flag.String("image-b", "", "signed NVM image in bank B (empty: bank B is blank)")
	ctl := flag.String("ctl", "", "NVM control socket (stage, upgrade, status); empty: off")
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
		b.banks[0] = raw
		if *imgB != "" {
			if b.banks[1], err = os.ReadFile(*imgB); err != nil {
				log.Fatalf("image-b: %v", err)
			}
		}
		b.load(0)
	}
	b.u = &vfu.Unit{ID: vfu.DevBoot, Version: 1, Caps: vfu.CapRTL | vfu.CapWindow, Log: log.Printf,
		Ops: vfu.UnitOps{
			Command: b.command,
			ReadReg: b.readReg,
			WriteReg: func(off, v uint32) {
				b.mu.Lock()
				switch off {
				case regStepSel:
					b.stepSel = v
				case regUpgReq:
					b.upgReq = 0 // acknowledged by the firmware
				}
				b.mu.Unlock()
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
	if *ctl != "" {
		b.serveCtl(*ctl)
	}
	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
		<-ch
		s.Close()
		os.Exit(0)
	}()
	log.Fatal(s.Serve())
}
