package vfu

import "sync"

// BAR describes one memory BAR of the device. A zero Size means the BAR is not implemented.
type BAR struct {
	Size     uint64 // power of two, at least 4 KiB
	Prefetch bool
}

// Info is the PCI identity and the BAR layout of a device.
type Info struct {
	Vendor, Device       uint16
	SubVendor, SubDevice uint16
	Class                uint32 // 24-bit class code: base, sub-class, programming interface
	Revision             uint8
	BARs                 [6]BAR
	LinkSpeed, LinkWidth uint8 // PCIe link capability, e.g. 1 (2.5 GT/s) and 1 (x1)
}

// Device is a PCI function served over vfio-user. Read and Write are called from one goroutine
// in the order the guest issued the accesses; p has the access width (1, 2, 4 or 8 bytes for
// register accesses), little endian.
type Device interface {
	Info() Info
	Read(bar int, off uint64, p []byte)
	Write(bar int, off uint64, p []byte)
}

// Attacher is notified when QEMU connects (the device is plugged in) and disconnects (unplugged).
type Attacher interface {
	Attach()
	Detach()
}

// Resetter is notified of a device reset (VFIO_USER_DEVICE_RESET).
type Resetter interface{ Reset() }

// MemoryEnabler is told when the guest sets or clears Memory Space Enable in the command register:
// for a card, the moment the machine's firmware has powered the slot and enumerated the card.
type MemoryEnabler interface{ MemoryEnabled(on bool) }

// Notifier receives, on every connection, the function that signals the device's MSI vector 0.
// The function returns an error while the guest has not enabled MSI.
type Notifier interface{ SetNotify(func() error) }

const (
	configSize = 4096
	capPCIe    = 0x40
	capMSI     = 0x80
)

// configSpace is the emulated PCI configuration space: a type-0 header with the IDs, memory BARs
// that size themselves, a PCI Express capability (version 2, endpoint) and an MSI capability
// (one vector, 32-bit address). QEMU emulates the MSI capability on its side: when the guest
// enables MSI, QEMU hands the server an eventfd for the vector (VFIO_USER_DEVICE_SET_IRQS), and a
// write to that eventfd becomes the MSI write to the machine's doorbell. QEMU's vfio-pci turns
// an endpoint on the root bus into a root-complex integrated endpoint, which is how the units of
// the chip appear; cards behind root ports stay endpoints.
type configSpace struct {
	mu   sync.Mutex
	info Info
	b    [configSize]byte
	init [configSize]byte
}

func newConfigSpace(info Info) *configSpace {
	c := &configSpace{info: info}
	b := c.b[:]
	le.PutUint16(b[0x00:], info.Vendor)
	le.PutUint16(b[0x02:], info.Device)
	le.PutUint16(b[0x06:], 0x0010) // capabilities list
	b[0x08] = info.Revision
	b[0x09] = byte(info.Class)
	b[0x0a] = byte(info.Class >> 8)
	b[0x0b] = byte(info.Class >> 16)
	b[0x0e] = 0x00
	for i, bar := range info.BARs {
		if bar.Size == 0 {
			continue
		}
		var v uint32 // 32-bit memory BAR
		if bar.Prefetch {
			v |= 0x8
		}
		le.PutUint32(b[0x10+4*i:], v)
	}
	le.PutUint16(b[0x2c:], info.SubVendor)
	le.PutUint16(b[0x2e:], info.SubDevice)
	b[0x34] = capPCIe
	b[0x3d] = 0 // no INTx pin: the device signals with MSI
	// PCI Express capability, version 2, device/port type 0 (endpoint)
	b[capPCIe] = 0x10
	b[capPCIe+1] = capMSI
	// MSI capability: one vector, 32-bit message address, no per-vector masking
	b[capMSI] = 0x05
	b[capMSI+1] = 0
	le.PutUint16(b[capMSI+0x02:], 0x0000)
	le.PutUint16(b[capPCIe+0x02:], 0x0002)
	le.PutUint32(b[capPCIe+0x04:], 0x00008000) // device capabilities: role-based error reporting
	speed, width := info.LinkSpeed, info.LinkWidth
	if speed == 0 {
		speed = 1
	}
	if width == 0 {
		width = 1
	}
	le.PutUint32(b[capPCIe+0x0c:], uint32(speed)|uint32(width)<<4) // link capabilities
	le.PutUint16(b[capPCIe+0x12:], uint16(speed)|uint16(width)<<4) // link status
	le.PutUint32(b[capPCIe+0x2c:], uint32(1)<<uint(speed))         // link capabilities 2: supported speeds
	copy(c.init[:], c.b[:])
	return c
}

func (c *configSpace) reset() {
	c.mu.Lock()
	copy(c.b[:], c.init[:])
	c.mu.Unlock()
}

func (c *configSpace) read(off uint64, p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range p {
		o := off + uint64(i)
		if o < configSize {
			p[i] = c.b[o]
		} else {
			p[i] = 0xff
		}
	}
}

// write applies the writable bits: command, BAR addresses (aligned to the BAR size), the
// interrupt line and the PCIe device and link control registers.
// memEnabled reports Memory Space Enable of the command register.
func (c *configSpace) memEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.b[0x04]&0x02 != 0
}

func (c *configSpace) write(off uint64, p []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range p {
		o := off + uint64(i)
		v := p[i]
		switch {
		case o == 0x04:
			c.b[o] = v & 0x46 // memory space, bus master, parity error response
		case o == 0x05:
			c.b[o] = v & 0x05 // SERR, INTx disable
		case o >= 0x10 && o < 0x28:
			bar := int(o-0x10) / 4
			size := c.info.BARs[bar].Size
			if size == 0 {
				continue
			}
			byteIdx := int(o-0x10) % 4
			mask := ^uint32(size - 1)
			m := byte(mask >> (8 * byteIdx))
			if byteIdx == 0 {
				m &= 0xf0 // type bits are read-only
			}
			c.b[o] = c.b[o]&^m | v&m
		case o == 0x3c:
			c.b[o] = v
		case o >= capPCIe+0x08 && o < capPCIe+0x0a, o >= capPCIe+0x10 && o < capPCIe+0x12:
			c.b[o] = v
		case o == capMSI+0x02:
			c.b[o] = v & 0x71 // MSI enable, multiple message enable
		case o >= capMSI+0x04 && o < capMSI+0x08:
			if o == capMSI+0x04 {
				v &= 0xfc // message address is dword aligned
			}
			c.b[o] = v
		case o >= capMSI+0x08 && o < capMSI+0x0a:
			c.b[o] = v
		}
	}
}
