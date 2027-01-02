package store

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/tym83/siliconetes/pkg/chip"
)

// Journal is the machine's non-volatile storage: an append-only log of committed changes.
// On power-up the boot sequence replays it into the object store engine (REPLAY commands
// carry the original revision, so resourceVersions survive a power cycle).
type Journal struct {
	mu sync.Mutex
	f  *os.File
	w  *bufio.Writer
}

const (
	recCreate  = 1
	recUpdate  = 2
	recDelete  = 3
	recCompact = 4
)

func OpenJournal(path string) (*Journal, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	j := &Journal{f: f, w: bufio.NewWriterSize(f, 1<<20)}
	go func() {
		for range time.Tick(200 * time.Millisecond) {
			j.mu.Lock()
			_ = j.w.Flush()
			_ = j.f.Sync()
			j.mu.Unlock()
		}
	}()
	return j, nil
}

// Close flushes the journal to stable storage.
func (j *Journal) Close() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.w.Flush(); err != nil {
		return err
	}
	return j.f.Sync()
}

// record: kind u8 | rev u64 | lease u64 | klen u32 | vlen u32 | key | value
func (j *Journal) Append(kind uint8, rev int64, key string, value []byte, lease int64) {
	if j == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var hdr [25]byte
	hdr[0] = kind
	binary.LittleEndian.PutUint64(hdr[1:], uint64(rev))
	binary.LittleEndian.PutUint64(hdr[9:], uint64(lease))
	binary.LittleEndian.PutUint32(hdr[17:], uint32(len(key)))
	binary.LittleEndian.PutUint32(hdr[21:], uint32(len(value)))
	_, _ = j.w.Write(hdr[:])
	_, _ = j.w.WriteString(key)
	_, _ = j.w.Write(value)
}

// Replay feeds every record back into the chip. It runs before the API is served.
func (j *Journal) Replay(s *Store) (int, error) {
	if _, err := j.f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	r := bufio.NewReaderSize(j.f, 1<<20)
	n := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	for {
		var hdr [25]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return n, err
		}
		kind := hdr[0]
		rev := binary.LittleEndian.Uint64(hdr[1:])
		lease := binary.LittleEndian.Uint64(hdr[9:])
		kl := binary.LittleEndian.Uint32(hdr[17:])
		vl := binary.LittleEndian.Uint32(hdr[21:])
		buf := make([]byte, kl+vl)
		if _, err := io.ReadFull(r, buf); err != nil {
			break
		}
		key, val := string(buf[:kl]), buf[kl:]
		switch kind {
		case recCompact:
			s.compactLocked(int64(rev))
		case recCreate, recUpdate, recDelete:
			var p uint64
			rk := uint32(kind - 1) // 0 create, 1 update, 2 delete
			if kind == recDelete {
				// the tombstone shares the last value buffer
				g := s.cmd(chip.OpGet, key, 0, 0, 0, 0, 0, 0)[0]
				p, vl = g.RecVPtr, g.RecVLen
				s.heap.retain(p)
			} else {
				p = s.heap.put(val)
			}
			s.cmd(chip.OpReplay, key, rev, p, vl, lease, rk, 0)
			s.ch.Events()
		}
		n++
	}
	_, err := j.f.Seek(0, io.SeekEnd)
	return n, err
}

// Snapshot flushes the journal and copies it to dst: a consistent image of the NVM at the current
// revision. Writers are held off while it is taken, so no record is half-written in the copy.
func (j *Journal) Snapshot(dst string) (int64, error) {
	if j == nil {
		return 0, fmt.Errorf("no NVM journal")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.w.Flush(); err != nil {
		return 0, err
	}
	if err := j.f.Sync(); err != nil {
		return 0, err
	}
	src, err := os.Open(j.f.Name())
	if err != nil {
		return 0, err
	}
	defer src.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, src)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	return n, os.Rename(tmp, dst)
}
