package vfu

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type client struct {
	t  *testing.T
	c  *net.UnixConn
	id uint16
}

func (c *client) call(cmd uint16, flags uint32, payload []byte) (header, []byte) {
	c.id++
	b := make([]byte, hdrSize+len(payload))
	header{ID: c.id, Command: cmd, Size: uint32(len(b)), Flags: flags}.put(b)
	copy(b[hdrSize:], payload)
	if _, err := c.c.Write(b); err != nil {
		c.t.Fatal(err)
	}
	if flags&flagNoReply != 0 {
		return header{}, nil
	}
	h, body, _, err := readMsg(c.c)
	if err != nil {
		c.t.Fatal(err)
	}
	if h.ID != c.id || h.Flags&flagReply == 0 {
		c.t.Fatalf("bad reply header %+v", h)
	}
	return h, body
}

func (c *client) rw(region uint32, off uint64, data []byte, n int, write bool, flags uint32) []byte {
	p := make([]byte, 16+len(data))
	le.PutUint64(p[0:], off)
	le.PutUint32(p[8:], region)
	if write {
		le.PutUint32(p[12:], uint32(len(data)))
		copy(p[16:], data)
		c.call(cmdRegionWrite, flags, p)
		return nil
	}
	le.PutUint32(p[12:], uint32(n))
	_, body := c.call(cmdRegionRead, 0, p[:16])
	return body[16:]
}

func (c *client) rd32(region uint32, off uint64) uint32 {
	return le.Uint32(c.rw(region, off, nil, 4, false, 0))
}
func (c *client) wr32(region uint32, off uint64, v uint32, posted bool) {
	var b [4]byte
	le.PutUint32(b[:], v)
	var f uint32
	if posted {
		f = flagNoReply
	}
	c.rw(region, off, b[:], 0, true, f)
}

func TestUnitOverVfioUser(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "u.sock")
	u := &Unit{ID: DevOSE, Version: 1, Caps: CapRTL, Ops: UnitOps{
		Command: func(cmd uint32, args [4]uint32, cfg [32]uint32) Result {
			return Result{Cycles: 1234, Res: [3]uint32{args[0] + cfg[2], cmd, 0}}
		},
		ReadReg: func(off uint32) uint32 { return 0xabcd0000 | off },
	}}
	attached := make(chan bool, 4)
	u.Ops.Attach = func() { attached <- true }
	u.Ops.Detach = func() { attached <- false }
	s := &Server{Path: sock, Dev: u}
	if err := s.Listen(); err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	defer s.Close()

	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, c: conn}
	v := make([]byte, 4)
	v = append(v, []byte(`{"capabilities":{"max_msg_fds":16}}`+"\x00")...)
	_, body := c.call(cmdVersion, 0, v)
	if !strings.Contains(string(body[4:]), `"max_data_xfer_size":1048576`) || body[len(body)-1] != 0 {
		t.Fatalf("version reply %q", body)
	}
	if !<-attached {
		t.Fatal("attach not reported")
	}
	_, body = c.call(cmdDevGetInfo, 0, make([]byte, 16))
	if le.Uint32(body[4:]) != devFlagPCI|devFlagReset || le.Uint32(body[8:]) != numRegions || le.Uint32(body[12:]) != numIRQs {
		t.Fatalf("device info %x", body)
	}
	ri := make([]byte, 32)
	le.PutUint32(ri[0:], 32)
	le.PutUint32(ri[8:], RegionConfig)
	_, body = c.call(cmdDevRegionInfo, 0, ri)
	if le.Uint64(body[16:]) != configSize {
		t.Fatalf("config region size %d", le.Uint64(body[16:]))
	}
	if id := c.rd32(RegionConfig, 0); id != uint32(DevOSE)<<16|VendorKS {
		t.Fatalf("vendor/device %08x", id)
	}
	if cl := c.rd32(RegionConfig, 8) >> 8; cl != ClassUnit {
		t.Fatalf("class %06x", cl)
	}
	// BAR sizing: all ones reads back the size mask
	c.wr32(RegionConfig, 0x10, 0xffffffff, false)
	if m := c.rd32(RegionConfig, 0x10); m != 0xfffff000 {
		t.Fatalf("BAR0 size mask %08x", m)
	}
	if cp := c.rd32(RegionConfig, 0x34) & 0xff; cp != capPCIe || c.rd32(RegionConfig, capPCIe)&0xff != 0x10 {
		t.Fatal("no PCIe capability")
	}
	if c.rd32(RegionBAR0, RegMagic) != UnitMagic || c.rd32(RegionBAR0, RegUnit) != uint32(DevOSE)<<16|1 {
		t.Fatal("unit identity")
	}
	c.wr32(RegionBAR0, RegCfg0+8, 7, true) // posted write, no reply
	c.wr32(RegionBAR0, RegArg0, 35, true)
	c.wr32(RegionBAR0, RegCmd, 9, true)
	deadline := time.Now().Add(2 * time.Second)
	for c.rd32(RegionBAR0, RegStatus)&StBusy != 0 {
		if time.Now().After(deadline) {
			t.Fatal("command never finished")
		}
	}
	if st := c.rd32(RegionBAR0, RegStatus); st&StDone == 0 || st&StError != 0 {
		t.Fatalf("status %x", st)
	}
	if c.rd32(RegionBAR0, RegCycLo) != 1234 || c.rd32(RegionBAR0, RegRes0) != 42 || c.rd32(RegionBAR0, RegRes0+4) != 9 {
		t.Fatal("command results")
	}
	if c.rd32(RegionBAR0, 0x210) != 0xabcd0210 {
		t.Fatal("unit-specific register")
	}
	u.Console([]byte("OK"))
	if c.rd32(RegionBAR0, RegLog) != LogValid|'O' || c.rd32(RegionBAR0, RegLog) != LogValid|'K' || c.rd32(RegionBAR0, RegLog) != 0 {
		t.Fatal("log stream")
	}
	conn.Close()
	if <-attached {
		t.Fatal("detach not reported")
	}
}
