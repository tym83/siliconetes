package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/sirupsen/logrus"
	"github.com/tym83/siliconetes/pkg/lms"
)

// rootOfTrust holds the fused LMS public key and, on the signing side, the private key with its
// one-time key counter. The machine itself only keeps the public key in OTP; the private key file
// stands for the vendor or owner who signs firmware and desired-state bundles.
type rootOfTrust struct {
	i       [16]byte
	root    [32]byte
	key     *lms.Key
	keyFile string
	sigFile string
	nextQ   uint32
}

type keyFile struct {
	I     string `json:"i"`
	Seed  string `json:"seed"`
	NextQ uint32 `json:"next_q"`
}

type sigFile struct {
	Digest string `json:"digest"`
	Q      uint32 `json:"q"`
	Sig    string `json:"sig"`
}

const otpFormat = "lms-sha256-m32-h10/lmots-sha256-n32-w4"

func decodeHex(s string, n int) []byte {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != n {
		return nil
	}
	return b
}

// loadRootOfTrust reads the OTP file, or fuses a fresh key pair into it on the first power-on.
// An empty otpFile gives an ephemeral key (a machine without storage).
func loadRootOfTrust(otpFile string) *rootOfTrust {
	r := &rootOfTrust{}
	if otpFile != "" {
		base := strings.TrimSuffix(otpFile, ".otp")
		r.keyFile, r.sigFile = base+".key", base+".sig"
	}
	if otpFile != "" {
		if data, err := os.ReadFile(otpFile); err == nil {
			f := strings.Fields(string(data))
			if len(f) != 3 || f[0] != otpFormat || decodeHex(f[1], 16) == nil || decodeHex(f[2], 32) == nil {
				logrus.Fatalf("otp %s: not an LMS public key (%s I root); this machine was fused by an older firmware", otpFile, otpFormat)
			}
			copy(r.i[:], decodeHex(f[1], 16))
			copy(r.root[:], decodeHex(f[2], 32))
			r.loadKey()
			return r
		}
	}
	var seed [32]byte
	if _, err := rand.Read(r.i[:]); err != nil {
		logrus.Fatalf("rng: %v", err)
	}
	if _, err := rand.Read(seed[:]); err != nil {
		logrus.Fatalf("rng: %v", err)
	}
	r.key = lms.New(r.i, seed)
	r.root = r.key.Root()
	if otpFile == "" {
		return r
	}
	kf, _ := json.Marshal(keyFile{I: hex.EncodeToString(r.i[:]), Seed: hex.EncodeToString(seed[:])})
	if err := os.WriteFile(r.keyFile, kf, 0o600); err != nil {
		logrus.Fatalf("signing key: %v", err)
	}
	if err := os.WriteFile(r.sigFile, []byte("{}\n"), 0o644); err != nil { // signatures of an older key are void
		logrus.Fatalf("signature: %v", err)
	}
	line := fmt.Sprintf("%s %x %x\n", otpFormat, r.i, r.root)
	if err := os.WriteFile(otpFile, []byte(line), 0o400); err != nil {
		logrus.Fatalf("otp: %v", err)
	}
	logrus.Infof("boot: first power-on, fused LMS public key I=%x root=%x into %s (signing key %s)", r.i, r.root, otpFile, r.keyFile)
	return r
}

func (r *rootOfTrust) loadKey() {
	data, err := os.ReadFile(r.keyFile)
	if err != nil {
		return // no signing key here: the machine boots only images signed elsewhere
	}
	var kf keyFile
	if json.Unmarshal(data, &kf) != nil || decodeHex(kf.I, 16) == nil || decodeHex(kf.Seed, 32) == nil {
		logrus.Fatalf("signing key %s: malformed", r.keyFile)
	}
	var seed [32]byte
	copy(seed[:], decodeHex(kf.Seed, 32))
	if string(decodeHex(kf.I, 16)) != string(r.i[:]) {
		logrus.Warnf("signing key %s does not belong to the fused public key", r.keyFile)
	}
	var i [16]byte
	copy(i[:], decodeHex(kf.I, 16))
	r.key = lms.New(i, seed)
	r.nextQ = kf.NextQ
}

// signature returns the stored signature of digest, signing it with the next one-time key if the
// digest changed and signing is enabled. The counter is saved before the signature is released, so
// a one-time key is never used twice even if the process dies in between.
func (r *rootOfTrust) signature(digest [32]byte) []byte {
	var sf sigFile
	if r.sigFile != "" {
		if data, err := os.ReadFile(r.sigFile); err == nil {
			_ = json.Unmarshal(data, &sf)
		}
	}
	old, _ := hex.DecodeString(sf.Sig)
	if sf.Digest == hex.EncodeToString(digest[:]) && len(old) == lms.SigLen {
		return old
	}
	if !*signImage || r.key == nil {
		if len(old) == lms.SigLen {
			logrus.Warnf("boot: firmware or bundle changed and is not re-signed; booting with the signature of %s", sf.Digest)
			return old
		}
		logrus.Warnf("boot: no signature for this image")
		return make([]byte, lms.SigLen)
	}
	q := r.nextQ
	if r.keyFile != "" {
		kf, _ := json.Marshal(keyFile{I: hex.EncodeToString(r.key.I[:]), Seed: hex.EncodeToString(r.key.Seed[:]), NextQ: q + 1})
		if err := os.WriteFile(r.keyFile, kf, 0o600); err != nil {
			logrus.Fatalf("signing key: %v", err)
		}
	}
	sig, err := r.key.Sign(q, digest[:])
	if err != nil {
		logrus.Fatalf("sign: %v", err)
	}
	r.nextQ = q + 1
	if r.sigFile != "" {
		out, _ := json.Marshal(sigFile{Digest: hex.EncodeToString(digest[:]), Q: q, Sig: hex.EncodeToString(sig)})
		if err := os.WriteFile(r.sigFile, out, 0o644); err != nil {
			logrus.Fatalf("signature: %v", err)
		}
	}
	logrus.Infof("boot: signed image digest %x with one-time key q=%d (%d left)", digest, q, lms.Leaves-1-int(q))
	return sig
}
