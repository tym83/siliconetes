// ks-image builds the signed NVM image of the kube-silicon machine: the boot ROM firmware and the
// desired-state bundle (with the unit manifest), signed with an LMS one-time key (RFC 8554) whose
// public key is fused into the OTP file the boot controller reads.
//
//	ks-image sign   -firmware fw.bin -bundle bundle.yaml -key machine.key -otp machine.otp -out image.nvm
//	ks-image tamper -in image.nvm -out bad.nvm     flips one bit of the bundle, keeps the signature
//	ks-image show   -in image.nvm                   prints the header and the bundle
package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/tym83/siliconetes/pkg/boot"
	"github.com/tym83/siliconetes/pkg/lms"
)

// otpFormat matches the fuse file of cmd/siliconetes: "<format> <I hex> <root hex>".
const otpFormat = "lms-sha256-m32-h10/lmots-sha256-n32-w4"

type keyFile struct {
	I     string `json:"i"`
	Seed  string `json:"seed"`
	NextQ uint32 `json:"next_q"`
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "ks-image: "+format+"\n", a...)
	os.Exit(1)
}

func loadOrCreateKey(keyPath, otpPath string) (*lms.Key, *keyFile) {
	var kf keyFile
	if data, err := os.ReadFile(keyPath); err == nil {
		if json.Unmarshal(data, &kf) != nil {
			die("%s: malformed key file", keyPath)
		}
	} else {
		var i [16]byte
		var seed [32]byte
		if _, err := rand.Read(i[:]); err != nil {
			die("rng: %v", err)
		}
		if _, err := rand.Read(seed[:]); err != nil {
			die("rng: %v", err)
		}
		kf = keyFile{I: hex.EncodeToString(i[:]), Seed: hex.EncodeToString(seed[:])}
	}
	ib, err1 := hex.DecodeString(kf.I)
	sb, err2 := hex.DecodeString(kf.Seed)
	if err1 != nil || err2 != nil || len(ib) != 16 || len(sb) != 32 {
		die("%s: malformed key", keyPath)
	}
	var i [16]byte
	var seed [32]byte
	copy(i[:], ib)
	copy(seed[:], sb)
	k := lms.New(i, seed)
	if _, err := os.Stat(otpPath); err != nil {
		line := fmt.Sprintf("%s %x %x\n", otpFormat, k.I, k.Root())
		if err := os.WriteFile(otpPath, []byte(line), 0o444); err != nil {
			die("otp: %v", err)
		}
		fmt.Printf("fused LMS public key I=%x root=%x into %s\n", k.I, k.Root(), otpPath)
	}
	return k, &kf
}

func cmdSign(args []string) {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	fwPath := fs.String("firmware", "", "boot ROM firmware (measured)")
	bdPath := fs.String("bundle", "", "desired-state bundle with the unit manifest")
	keyPath := fs.String("key", "machine.key", "signing key (created on first use)")
	otpPath := fs.String("otp", "machine.otp", "OTP fuse file with the public key (written on first use)")
	out := fs.String("out", "image.nvm", "NVM image")
	fs.Parse(args)
	fw, err := os.ReadFile(*fwPath)
	if err != nil {
		die("%v", err)
	}
	bd, err := os.ReadFile(*bdPath)
	if err != nil {
		die("%v", err)
	}
	k, kf := loadOrCreateKey(*keyPath, *otpPath)
	ref := boot.Reference(fw, bd)
	q := kf.NextQ
	kf.NextQ = q + 1 // the counter is saved before the signature is released
	data, _ := json.Marshal(kf)
	if err := os.WriteFile(*keyPath, data, 0o600); err != nil {
		die("key: %v", err)
	}
	sig, err := k.Sign(q, ref[:])
	if err != nil {
		die("sign: %v", err)
	}
	img, err := boot.Image(fw, bd, sig)
	if err != nil {
		die("%v", err)
	}
	if err := os.WriteFile(*out, words(img), 0o644); err != nil {
		die("%v", err)
	}
	fmt.Printf("signed digest %x with one-time key q=%d (%d left); image %s: %d words (firmware %d B, bundle %d B, signature %d B)\n",
		ref, q, lms.Leaves-1-int(q), *out, len(img), len(fw), len(bd), len(sig))
}

func words(img []uint32) []byte {
	b := make([]byte, 4*len(img))
	for i, w := range img {
		binary.BigEndian.PutUint32(b[4*i:], w)
	}
	return b
}

func cmdTamper(args []string) {
	fs := flag.NewFlagSet("tamper", flag.ExitOnError)
	in := fs.String("in", "image.nvm", "signed image")
	out := fs.String("out", "tampered.nvm", "image with one flipped bundle bit")
	fs.Parse(args)
	b, err := os.ReadFile(*in)
	if err != nil || len(b) < 8 {
		die("read %s: %v", *in, err)
	}
	fw, bd := int(binary.BigEndian.Uint16(b[4:])), int(binary.BigEndian.Uint16(b[6:]))
	if bd == 0 {
		die("no bundle")
	}
	pos := 8 + 4*fw + 4*(bd/2) // a byte in the middle of the bundle
	fmt.Printf("flipping bit 0 of byte %d (bundle byte %d): %q -> ", pos, pos-8-4*fw, b[pos])
	b[pos] ^= 1
	fmt.Printf("%q\n", b[pos])
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		die("%v", err)
	}
}

func cmdShow(args []string) {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	in := fs.String("in", "image.nvm", "image")
	fs.Parse(args)
	b, err := os.ReadFile(*in)
	if err != nil || len(b) < 8 {
		die("read %s: %v", *in, err)
	}
	fw, bd := int(binary.BigEndian.Uint16(b[4:])), int(binary.BigEndian.Uint16(b[6:]))
	fmt.Printf("magic %q, firmware %d words, bundle %d words, signature %d words\n", b[0:4], fw, bd,
		len(b)/4-2-fw-bd)
	fmt.Printf("%s", b[8+4*fw:8+4*fw+4*bd])
}

func main() {
	if len(os.Args) < 2 {
		die("usage: ks-image sign|tamper|show ...")
	}
	switch os.Args[1] {
	case "sign":
		cmdSign(os.Args[2:])
	case "tamper":
		cmdTamper(os.Args[2:])
	case "show":
		cmdShow(os.Args[2:])
	default:
		die("unknown command %q", os.Args[1])
	}
}
