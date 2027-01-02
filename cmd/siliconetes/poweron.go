package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"strings"

	"github.com/sirupsen/logrus"
	"github.com/tym83/siliconetes/pkg/boot"
	"github.com/tym83/siliconetes/pkg/chip"
	"github.com/tym83/siliconetes/pkg/store"
)

var (
	bundlePath = flag.String("bundle", "", "signed desired-state bundle stored in NVM and measured at boot (default: built-in)")
	otpPath    = flag.String("otp", "", "OTP fuse file with the reference digest; created on first power-on if missing (default: next to the journal)")
	blankOK    = flag.Bool("otp-blank-ok", true, "fuse: allow a blank-machine boot without storage")
	noNVM      = flag.Bool("no-nvm", false, "power on without the NVM (no image, no journal)")
	sramFault  = flag.Int("sram-fault", -1, "make one object-memory SRAM word stuck at zero (BIST demo)")
	bootVCD    = flag.String("boot-vcd", "", "write a VCD trace of the boot sequencer")
)

const defaultBundle = `apiVersion: siliconetes.dev/v1alpha1
kind: DesiredState
metadata:
  name: machine
spec:
  kubernetes: v1.38.0
  sources: []
`

// firmwareManifest is the measured firmware: the digest of the running emulator binary and its
// module versions, the way a measured-boot event log lists the components it loaded.
func firmwareManifest() []byte {
	var b strings.Builder
	b.WriteString("siliconetes-firmware v1\n")
	if exe, err := os.Executable(); err == nil {
		if data, err := os.ReadFile(exe); err == nil {
			fmt.Fprintf(&b, "binary sha256:%x\n", sha256.Sum256(data))
		}
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			if strings.Contains(d.Path, "kine") || strings.Contains(d.Path, "etcd") {
				fmt.Fprintf(&b, "%s %s\n", d.Path, d.Version)
			}
		}
	}
	return []byte(b.String())
}

// powerOn runs the Verilated boot sequencer from power-good to SERVING. The object log replay of the
// store runs inside the REPLAY step; the sequencer waits the cycles the object store engine spent.
// It returns only when the machine serves; a halt exits the process before the host interface opens.
func powerOn(ctx context.Context, ch *chip.Chip, st *store.Store, journal string) {
	fw := firmwareManifest()
	bundle := []byte(defaultBundle)
	if *bundlePath != "" {
		var err error
		if bundle, err = os.ReadFile(*bundlePath); err != nil {
			logrus.Fatalf("bundle: %v", err)
		}
	}
	img, err := boot.Image(fw, bundle)
	if err != nil {
		logrus.Fatalf("image: %v", err)
	}
	otpFile := *otpPath
	if otpFile == "" && journal != "" {
		otpFile = journal + ".otp"
	}
	var otp [32]byte
	if otpFile != "" {
		if data, err := os.ReadFile(otpFile); err == nil {
			d, err := hex.DecodeString(strings.TrimSpace(string(data)))
			if err != nil || len(d) != 32 {
				logrus.Fatalf("otp %s: not a SHA-256 digest", otpFile)
			}
			copy(otp[:], d)
		} else {
			otp = boot.Reference(fw, bundle)
			if err := os.WriteFile(otpFile, []byte(hex.EncodeToString(otp[:])+"\n"), 0o400); err != nil {
				logrus.Fatalf("otp: %v", err)
			}
			logrus.Infof("boot: first power-on, fused reference digest %x into %s", otp, otpFile)
		}
	} else {
		otp = boot.Reference(fw, bundle)
	}

	seq := boot.New(img, !*noNVM, 12, otp, *blankOK, int32(*sramFault))
	defer seq.Free()
	if *bootVCD != "" {
		if err := seq.TraceOpen(*bootVCD); err != nil {
			logrus.Fatalf("boot vcd: %v", err)
		}
	}
	var replayCycles uint64
	res := seq.Run(50_000_000)
	if res == boot.Replay {
		c0 := ch.Stats().Cycles
		err := st.Start(ctx)
		replayCycles = ch.Stats().Cycles - c0
		if err != nil {
			logrus.Errorf("replay: %v", err)
		}
		seq.ReplayDone(replayCycles, err != nil)
		res = seq.Run(50_000_000)
	}
	for _, line := range strings.Split(strings.TrimRight(seq.Console(), "\r\n"), "\n") {
		fmt.Fprintf(os.Stderr, "console: %s\n", strings.TrimRight(line, "\r"))
	}
	var sb strings.Builder
	for _, s := range seq.Steps() {
		fmt.Fprintf(&sb, " %s@%d", boot.StepNames[s.Step], s.Cycle)
	}
	d := seq.Digest()
	logrus.Infof("boot: steps (cycle of entry):%s", sb.String())
	logrus.Infof("boot: measured digest %x, object log replay %d cycles", d, replayCycles)
	if res != boot.Serving {
		logrus.Errorf("boot: machine halted with E%d (%s) at cycle %d; the CPU complex stays in reset",
			seq.Err(), boot.ErrNames[seq.Err()], seq.Cycles())
		os.Exit(3)
	}
}
