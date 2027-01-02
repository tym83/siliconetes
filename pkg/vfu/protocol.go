// Package vfu is a vfio-user server in pure Go. It lets a Go model of a siliconetes unit or card
// appear as a PCI device inside the kube-silicon virtual machine: QEMU attaches it with
// -device vfio-user-pci,socket=<path> (or device_add over QMP), and every access of the guest to
// the device's configuration space or BARs arrives here as a vfio-user message.
//
// The implementation follows the vfio-user protocol as spoken by the QEMU client
// (hw/vfio-user/protocol.h in QEMU v11.2.0): version negotiation, device, region and IRQ
// information, region reads and writes, DMA map and unmap (accepted, not used: the devices do not
// touch guest memory), interrupt file descriptors (eventfds; the devices signal MSI vector 0) and
// reset.
package vfu

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
)

// Commands (enum vfio_user_command).
const (
	cmdVersion       = 1
	cmdDMAMap        = 2
	cmdDMAUnmap      = 3
	cmdDevGetInfo    = 4
	cmdDevRegionInfo = 5
	cmdDevRegionFDs  = 6
	cmdDevIRQInfo    = 7
	cmdDevSetIRQs    = 8
	cmdRegionRead    = 9
	cmdRegionWrite   = 10
	cmdDMARead       = 11
	cmdDMAWrite      = 12
	cmdDevReset      = 13
	cmdDirtyPages    = 14
	cmdRegionWrMulti = 15
	cmdDevFeature    = 16
)

// Header flags.
const (
	flagReply   = 0x1
	flagNoReply = 0x10
	flagError   = 0x20
)

// VFIO PCI region and IRQ indices (linux/vfio.h).
const (
	RegionBAR0   = 0
	RegionROM    = 6
	RegionConfig = 7
	RegionVGA    = 8
	numRegions   = 9

	irqINTx  = 0
	irqMSI   = 1
	irqMSIX  = 2
	irqERR   = 3
	irqREQ   = 4
	numIRQs  = 5
	hdrSize  = 16
	maxXfer  = 1 << 20
	maxFDs   = 8
	errnoInv = int(syscall.EINVAL)
)

const (
	devFlagReset = 1 << 0
	devFlagPCI   = 1 << 1

	regionFlagRead  = 1 << 0
	regionFlagWrite = 1 << 1

	irqFlagEventfd    = 1 << 0
	irqFlagMaskable   = 1 << 1
	irqFlagAutomasked = 1 << 2

	irqSetDataNone    = 1 << 0
	irqSetDataBool    = 1 << 1
	irqSetDataEventfd = 1 << 2
	irqSetActionMask  = 1 << 3
	irqSetActionUnmsk = 1 << 4
	irqSetActionTrig  = 1 << 5
)

type header struct {
	ID      uint16
	Command uint16
	Size    uint32
	Flags   uint32
	Error   uint32
}

var le = binary.LittleEndian

func (h header) put(b []byte) {
	le.PutUint16(b[0:], h.ID)
	le.PutUint16(b[2:], h.Command)
	le.PutUint32(b[4:], h.Size)
	le.PutUint32(b[8:], h.Flags)
	le.PutUint32(b[12:], h.Error)
}

func parseHeader(b []byte) header {
	return header{le.Uint16(b[0:]), le.Uint16(b[2:]), le.Uint32(b[4:]), le.Uint32(b[8:]), le.Uint32(b[12:])}
}

// Logger receives one line per notable event (connection, reset, errors). Nil discards.
type Logger func(format string, args ...any)

// Server serves one device on a UNIX socket, one client connection at a time. A new connection
// after the previous one closed is a new attachment (device_add after device_del).
type Server struct {
	Path string
	Dev  Device
	Log  Logger

	mu   sync.Mutex
	irqs map[int][]int // IRQ index -> eventfds
	conn *net.UnixConn
	ln   *net.UnixListener
}

func (s *Server) logf(format string, args ...any) {
	if s.Log != nil {
		s.Log(format, args...)
	}
}

// Listen removes a stale socket file and starts listening.
func (s *Server) Listen() error {
	_ = os.Remove(s.Path)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: s.Path, Net: "unix"})
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

// Serve accepts connections until the listener is closed.
func (s *Server) Serve() error {
	if s.ln == nil {
		if err := s.Listen(); err != nil {
			return err
		}
	}
	for {
		c, err := s.ln.AcceptUnix()
		if err != nil {
			return err
		}
		s.handle(c)
	}
}

// Close stops the listener and the current connection.
func (s *Server) Close() {
	if s.ln != nil {
		s.ln.Close()
	}
	s.mu.Lock()
	if s.conn != nil {
		s.conn.Close()
	}
	s.mu.Unlock()
}

// Interrupt signals interrupt index/vector through its eventfd, if the client configured one.
func (s *Server) Interrupt(index, vector int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fds := s.irqs[index]
	if vector >= len(fds) || fds[vector] < 0 {
		return fmt.Errorf("vfu: irq %d/%d not configured", index, vector)
	}
	var one [8]byte
	le.PutUint64(one[:], 1)
	_, err := syscall.Write(fds[vector], one[:])
	return err
}

func (s *Server) closeIRQs() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, fds := range s.irqs {
		for _, fd := range fds {
			if fd >= 0 {
				syscall.Close(fd)
			}
		}
	}
	s.irqs = map[int][]int{}
}

func (s *Server) handle(c *net.UnixConn) {
	s.mu.Lock()
	s.conn = c
	s.irqs = map[int][]int{}
	s.mu.Unlock()
	if n, ok := s.Dev.(Notifier); ok {
		n.SetNotify(func() error { return s.Interrupt(irqMSI, 0) })
	}
	if a, ok := s.Dev.(Attacher); ok {
		a.Attach() // first: a card learns its identity when it is inserted
	}
	cfg := newConfigSpace(s.Dev.Info())
	s.logf("vfio-user: client connected on %s", s.Path)
	err := s.loop(c, cfg)
	if err != nil && !errors.Is(err, io.EOF) {
		s.logf("vfio-user: connection error: %v", err)
	}
	c.Close()
	s.closeIRQs()
	s.mu.Lock()
	s.conn = nil
	s.mu.Unlock()
	if n, ok := s.Dev.(Notifier); ok {
		n.SetNotify(nil)
	}
	s.logf("vfio-user: client disconnected from %s", s.Path)
	if a, ok := s.Dev.(Attacher); ok {
		a.Detach()
	}
}

// readMsg reads one message and the file descriptors that came with it.
func readMsg(c *net.UnixConn) (header, []byte, []int, error) {
	var fds []int
	oob := make([]byte, syscall.CmsgSpace(4*maxFDs))
	hb := make([]byte, hdrSize)
	got := 0
	for got < hdrSize {
		n, oobn, _, _, err := c.ReadMsgUnix(hb[got:], oob)
		if oobn > 0 {
			fds = append(fds, parseFDs(oob[:oobn])...)
		}
		if n == 0 && err == nil {
			err = io.EOF
		}
		if err != nil {
			closeFDs(fds)
			return header{}, nil, nil, err
		}
		got += n
	}
	h := parseHeader(hb)
	if h.Size < hdrSize || h.Size > maxXfer+4096 {
		closeFDs(fds)
		return h, nil, nil, fmt.Errorf("bad message size %d", h.Size)
	}
	body := make([]byte, h.Size-hdrSize)
	got = 0
	for got < len(body) {
		n, oobn, _, _, err := c.ReadMsgUnix(body[got:], oob)
		if oobn > 0 {
			fds = append(fds, parseFDs(oob[:oobn])...)
		}
		if n == 0 && err == nil {
			err = io.EOF
		}
		if err != nil {
			closeFDs(fds)
			return h, nil, nil, err
		}
		got += n
	}
	return h, body, fds, nil
}

func parseFDs(oob []byte) []int {
	msgs, err := syscall.ParseSocketControlMessage(oob)
	if err != nil {
		return nil
	}
	var out []int
	for _, m := range msgs {
		if fds, err := syscall.ParseUnixRights(&m); err == nil {
			out = append(out, fds...)
		}
	}
	return out
}

func closeFDs(fds []int) {
	for _, fd := range fds {
		syscall.Close(fd)
	}
}

func reply(c *net.UnixConn, req header, payload []byte) error {
	if req.Flags&flagNoReply != 0 {
		return nil
	}
	b := make([]byte, hdrSize+len(payload))
	header{ID: req.ID, Command: req.Command, Size: uint32(len(b)), Flags: flagReply}.put(b)
	copy(b[hdrSize:], payload)
	_, err := c.Write(b)
	return err
}

func replyErr(c *net.UnixConn, req header, errno int) error {
	if req.Flags&flagNoReply != 0 {
		return nil
	}
	b := make([]byte, hdrSize)
	header{ID: req.ID, Command: req.Command, Size: hdrSize, Flags: flagReply | flagError, Error: uint32(errno)}.put(b)
	_, err := c.Write(b)
	return err
}

const versionCaps = `{"capabilities":{"max_msg_fds":8,"max_data_xfer_size":1048576,"pgsizes":4096,"max_dma_maps":65535}}`

func (s *Server) loop(c *net.UnixConn, cfg *configSpace) error {
	info := cfg.info
	for {
		h, body, fds, err := readMsg(c)
		if err != nil {
			return err
		}
		if h.Flags&0xf == flagReply {
			closeFDs(fds) // replies to server-initiated requests: none are sent
			continue
		}
		switch h.Command {
		case cmdVersion:
			p := make([]byte, 4, 4+len(versionCaps)+1)
			p = append(p, versionCaps...)
			p = append(p, 0)
			err = reply(c, h, p)
		case cmdDMAMap, cmdDMAUnmap:
			closeFDs(fds)
			fds = nil
			err = reply(c, h, body)
		case cmdDevGetInfo:
			p := make([]byte, 16)
			le.PutUint32(p[0:], 16)
			le.PutUint32(p[4:], devFlagPCI|devFlagReset)
			le.PutUint32(p[8:], numRegions)
			le.PutUint32(p[12:], numIRQs)
			err = reply(c, h, p)
		case cmdDevRegionInfo:
			if len(body) < 32 {
				err = replyErr(c, h, errnoInv)
				break
			}
			idx := le.Uint32(body[8:])
			var size uint64
			switch {
			case idx < 6:
				size = info.BARs[idx].Size
			case idx == RegionConfig:
				size = configSize
			}
			p := make([]byte, 32)
			le.PutUint32(p[0:], 32)
			if size > 0 {
				le.PutUint32(p[4:], regionFlagRead|regionFlagWrite)
			}
			le.PutUint32(p[8:], idx)
			le.PutUint64(p[16:], size)
			err = reply(c, h, p)
		case cmdDevIRQInfo:
			if len(body) < 16 {
				err = replyErr(c, h, errnoInv)
				break
			}
			idx := le.Uint32(body[8:])
			var flags, count uint32
			switch idx {
			case irqINTx:
				flags, count = irqFlagEventfd|irqFlagMaskable|irqFlagAutomasked, 1
			case irqMSI:
				flags, count = irqFlagEventfd, 1
			case irqERR, irqREQ:
				flags, count = irqFlagEventfd, 1
			default:
				flags, count = irqFlagEventfd, 0
			}
			p := make([]byte, 16)
			le.PutUint32(p[0:], 16)
			le.PutUint32(p[4:], flags)
			le.PutUint32(p[8:], idx)
			le.PutUint32(p[12:], count)
			err = reply(c, h, p)
		case cmdDevSetIRQs:
			if len(body) < 20 {
				closeFDs(fds)
				fds = nil
				err = replyErr(c, h, errnoInv)
				break
			}
			flags, idx := le.Uint32(body[4:]), int(le.Uint32(body[8:]))
			start, count := int(le.Uint32(body[12:])), int(le.Uint32(body[16:]))
			if flags&irqSetDataNone != 0 && flags&irqSetActionTrig != 0 && count == 0 {
				// disable the whole index (MSI switched off by the guest)
				s.mu.Lock()
				for _, fd := range s.irqs[idx] {
					if fd >= 0 {
						syscall.Close(fd)
					}
				}
				delete(s.irqs, idx)
				s.mu.Unlock()
				s.logf("vfio-user: irq index %d disabled", idx)
			}
			if flags&irqSetDataEventfd != 0 && flags&irqSetActionTrig != 0 {
				s.mu.Lock()
				cur := s.irqs[idx]
				for len(cur) < start+count {
					cur = append(cur, -1)
				}
				for i := 0; i < count; i++ {
					if cur[start+i] >= 0 {
						syscall.Close(cur[start+i])
						cur[start+i] = -1
					}
					if i < len(fds) {
						cur[start+i] = fds[i]
					}
				}
				s.irqs[idx] = cur
				s.mu.Unlock()
				if len(fds) > 0 {
					s.logf("vfio-user: irq index %d vectors %d..%d bound to eventfds", idx, start, start+count-1)
				}
				fds = nil
			}
			closeFDs(fds)
			fds = nil
			err = reply(c, h, nil)
		case cmdRegionRead:
			if len(body) < 16 {
				err = replyErr(c, h, errnoInv)
				break
			}
			off, region, count := le.Uint64(body[0:]), le.Uint32(body[8:]), le.Uint32(body[12:])
			if count > maxXfer {
				err = replyErr(c, h, int(syscall.E2BIG))
				break
			}
			p := make([]byte, 16+count)
			copy(p, body[:16])
			s.access(cfg, info, region, off, p[16:], false)
			err = reply(c, h, p)
		case cmdRegionWrite:
			if len(body) < 16 {
				err = replyErr(c, h, errnoInv)
				break
			}
			off, region, count := le.Uint64(body[0:]), le.Uint32(body[8:]), le.Uint32(body[12:])
			if int(count) > len(body)-16 {
				err = replyErr(c, h, errnoInv)
				break
			}
			s.access(cfg, info, region, off, body[16:16+count], true)
			err = reply(c, h, body[:16])
		case cmdDevReset:
			if r, ok := s.Dev.(Resetter); ok {
				r.Reset()
			}
			cfg.reset()
			err = reply(c, h, nil)
		default:
			closeFDs(fds)
			fds = nil
			err = replyErr(c, h, int(syscall.ENOSYS))
			if h.Command == cmdDevFeature {
				err = nil
				_ = replyErr(c, h, errnoInv)
			}
		}
		closeFDs(fds)
		if err != nil {
			return err
		}
	}
}

func (s *Server) access(cfg *configSpace, info Info, region uint32, off uint64, p []byte, write bool) {
	switch {
	case region == RegionConfig:
		if write {
			was := cfg.memEnabled()
			cfg.write(off, p)
			if now := cfg.memEnabled(); now != was {
				if m, ok := s.Dev.(MemoryEnabler); ok {
					m.MemoryEnabled(now)
				}
			}
		} else {
			cfg.read(off, p)
		}
	case region < 6 && info.BARs[region].Size > 0 && off+uint64(len(p)) <= info.BARs[region].Size:
		if write {
			s.Dev.Write(int(region), off, p)
		} else {
			s.Dev.Read(int(region), off, p)
		}
	default:
		if !write {
			for i := range p {
				p[i] = 0xff
			}
		}
	}
}
