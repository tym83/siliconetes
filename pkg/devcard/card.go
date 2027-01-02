package devcard

import (
	"crypto/sha1"
	"fmt"
)

// Descriptor record types (rtl/xbus/README.md).
const (
	DescAdded      = 1
	DescRemoved    = 2
	DescEnumFailed = 3
)

// Descriptor is a decoded xbus device descriptor record.
type Descriptor struct {
	Type, Slot, NCaps, Class, NGroups uint32
	Vendor, Device                    uint32
	ClassCode, Revision               uint32
	BARSize                           [2]uint32
	CapIDs                            []uint32
	FWVersion                         uint32
	Groups                            []APIGroup
	Raw                               []uint32
}

// APIGroup is one entry of the card-contract capability.
type APIGroup struct{ Group, MinVer, MaxVer uint32 }

var groupNames = map[uint32]string{
	0x01: "core", 0x02: "apps", 0x03: "batch", 0x10: "networking.k8s.io", 0x11: "discovery.k8s.io",
	0x12: "gateway.networking.k8s.io", 0x13: "cilium.io", 0x20: "resource.k8s.io", 0x21: "node.k8s.io",
	0x22: "storage.k8s.io", 0x23: "snapshot.storage.k8s.io", 0x30: "admissionregistration.k8s.io",
	0x31: "metrics.k8s.io", 0x32: "certificates.k8s.io", 0x33: "rbac.authorization.k8s.io",
	0x34: "policy", 0x35: "coordination.k8s.io", 0x40: "source.toolkit.fluxcd.io",
	0x41: "kustomize.toolkit.fluxcd.io",
}

var versionNames = []string{"", "v1alpha1", "v1alpha2", "v1alpha3", "v1beta1", "v1beta2", "v1beta3",
	"v1", "v2alpha1", "v2beta1", "v2"}

var classNames = []string{"", "network", "storage", "policy", "identity", "observability", "gitops", "device"}

func (g APIGroup) String() string {
	name := groupNames[g.Group]
	if name == "" {
		name = fmt.Sprintf("group-0x%02x", g.Group)
	}
	return fmt.Sprintf("%s %s..%s", name, verName(g.MinVer), verName(g.MaxVer))
}

func verName(v uint32) string {
	if int(v) < len(versionNames) && v > 0 {
		return versionNames[v]
	}
	return fmt.Sprintf("v?%d", v)
}

// ClassName names a card-contract function class.
func ClassName(c uint32) string {
	if int(c) < len(classNames) && c > 0 {
		return classNames[c]
	}
	return fmt.Sprintf("class-%d", c)
}

// DecodeDescriptor decodes the beats of one descriptor record.
func DecodeDescriptor(b []uint32) (Descriptor, error) {
	if len(b) == 0 {
		return Descriptor{}, fmt.Errorf("empty descriptor")
	}
	d := Descriptor{Raw: b, Type: b[0] >> 28, Slot: (b[0] >> 24) & 0xF, NCaps: (b[0] >> 20) & 0xF,
		Class: (b[0] >> 16) & 0xF, NGroups: (b[0] >> 12) & 0xF}
	if d.Type != DescAdded {
		return d, nil
	}
	if len(b) != 10 {
		return d, fmt.Errorf("ADDED descriptor with %d beats, want 10", len(b))
	}
	d.Vendor, d.Device = b[1]&0xFFFF, b[1]>>16
	d.ClassCode, d.Revision = b[2]>>8, b[2]&0xFF
	d.BARSize = [2]uint32{b[3], b[4]}
	for i := uint32(0); i < d.NCaps && i < 8; i++ {
		d.CapIDs = append(d.CapIDs, (b[5+i/4]>>(8*(i%4)))&0xFF)
	}
	d.FWVersion = b[7] >> 16
	for i := uint32(0); i < d.NGroups && i < 4; i++ {
		e := (b[8+i/2] >> (16 * (i % 2))) & 0xFFFF
		d.Groups = append(d.Groups, APIGroup{Group: e & 0xFF, MinVer: (e >> 8) & 0xF, MaxVer: e >> 12})
	}
	return d, nil
}

// Products known to the firmware, from the PCI ID Repository (rtl/gpu/README.md).
var products = map[uint32]string{
	0x10DE<<16 | 0x2330: "NVIDIA H100 SXM5 80GB",
	0x10DE<<16 | 0x2331: "NVIDIA H100 PCIe",
}

// BAR0 register offsets of gpu_card.
const (
	RegArchID    = 0x000
	RegMemSizeMB = 0x004
	RegMIGSlices = 0x008
	RegMIGProf   = 0x00C
	RegTemp      = 0x010
	RegECCSBE    = 0x014
	RegECCDBE    = 0x018
	RegXid       = 0x01C
	RegStatus    = 0x020
	RegIRQMask   = 0x024
	RegSBEThresh = 0x028
)

// STATUS bits.
const (
	StSlowdown = 1 << 0
	StShutdown = 1 << 1
	StECCStorm = 1 << 2
	StDBE      = 1 << 3
	StXid      = 1 << 4
	StMIGBusy  = 1 << 5
	StMIGErr   = 1 << 6
	faultBits  = StSlowdown | StShutdown | StECCStorm | StDBE | StXid
)

// Card is an enumerated device: what discovery reported plus what the firmware read from BAR0.
type Card struct {
	Desc        Descriptor
	Slot        uint32
	Product     string
	UUID        string
	BARBase     [2]uint32
	ArchID      uint32
	MemoryMiB   uint32
	MIGSlices   uint32
	MIGProfile  uint32
	LinkSpeed   uint32 // PCIe link status speed code
	LinkWidth   uint32
	EnumCycles  uint64 // firmware enumeration (BAR assignment, windows, register reads)
	AttachCycle uint64
}

// Health is one telemetry sample read over BAR0.
type Health struct {
	Cycle    uint64
	TempC    uint32
	SBE, DBE uint32
	Xid      uint32
	Status   uint32
	Lost     bool // the card stopped answering on the bus
}

// Condition is a firmware health verdict that the DRA layer turns into a device taint.
type Condition struct {
	Key, Value string
	Effect     string // NoSchedule or NoExecute
}

// Conditions maps a telemetry sample to taint conditions.
func (h Health) Conditions() []Condition {
	var c []Condition
	if h.Status&StShutdown != 0 {
		c = append(c, Condition{"gpu.siliconetes.io/thermal-shutdown", fmt.Sprint(h.TempC), "NoExecute"})
	} else if h.Status&StSlowdown != 0 {
		c = append(c, Condition{"gpu.siliconetes.io/thermal-slowdown", fmt.Sprint(h.TempC), "NoSchedule"})
	}
	if h.Status&StDBE != 0 {
		c = append(c, Condition{"gpu.siliconetes.io/ecc-uncorrectable", fmt.Sprint(h.DBE), "NoExecute"})
	} else if h.Status&StECCStorm != 0 {
		c = append(c, Condition{"gpu.siliconetes.io/ecc-storm", fmt.Sprint(h.SBE), "NoSchedule"})
	}
	if h.Lost {
		return []Condition{{"gpu.siliconetes.io/fallen-off-bus", "79", "NoExecute"}}
	}
	if h.Status&StXid != 0 && !(h.Xid == 48 && h.Status&StDBE != 0) {
		c = append(c, Condition{"gpu.siliconetes.io/xid", fmt.Sprint(h.Xid), "NoExecute"})
	}
	return c
}

// cardUUID derives a stable GPU-style UUID. The card model has no serial-number register, so the
// firmware derives it from the node, the slot and the card identity.
func cardUUID(node string, slot, vendor, device uint32) string {
	h := sha1.Sum([]byte(fmt.Sprintf("%s/%d/%04x:%04x", node, slot, vendor, device)))
	return fmt.Sprintf("GPU-%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// MIG profiles of gpu_card: profile -> (instances, slices per instance, MiB per instance).
var MIGProfiles = map[uint32]struct {
	Name                    string
	Instances, Slices, MiB uint32
}{
	1: {"1g.10gb", 7, 1, 10240},
	2: {"2g.20gb", 3, 2, 20480},
	3: {"3g.40gb", 2, 3, 40960},
	4: {"4g.40gb", 1, 4, 40960},
	7: {"7g.80gb", 1, 7, 81920},
}
