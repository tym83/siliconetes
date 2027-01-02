package engine

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"

	"github.com/tym83/siliconetes/pkg/pgcard"
)

// Resource manager ids and info codes (src/include/access/rmgrlist.h,
// heapam_xlog.h, xact.h).
const (
	RmXact = 1
	RmHeap = 10

	XlogXactCommit = 0x00
	XlogXactAbort  = 0x20
	XlogHeapInsert = 0x00
	XlogHeapDelete = 0x10
	XlogHeapUpdate = 0x20

	// XLogRecordHeaderLen is SizeOfXLogRecord; xl_crc is its last field.
	XLogRecordHeaderLen = 24
	walStartLSN         = 0x01000000 // first segment of timeline 1
)

// WAL appends XLogRecord-framed records. The header layout is PostgreSQL's
// (xl_tot_len, xl_xid, xl_prev, xl_info, xl_rmid, 2 bytes padding, xl_crc) and
// xl_crc is CRC-32C over the payload and then the first 20 header bytes, as in
// XLogRecordAssemble; the checksum is computed by the card's crc32c block.
// The payload is this firmware's own compact format (relation, block, offset,
// tuple), not PostgreSQL's block references, and records are not split into
// WAL pages, so the stream is not readable by pg_waldump.
type WAL struct {
	card      *pgcard.Card
	f         *os.File
	lsn, prev uint64
	Records   uint64
	Bytes     uint64
	CRCCycles uint64
}

func openWAL(card *pgcard.Card, dir string) (*WAL, error) {
	w := &WAL{card: card, lsn: walStartLSN}
	if dir == "" {
		return w, nil
	}
	if err := os.MkdirAll(filepath.Join(dir, "pg_wal"), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "pg_wal", "000000010000000000000001"),
		os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	w.f = f
	return w, nil
}

// Insert appends one record and returns its LSN (the position of its header).
func (w *WAL) Insert(xid uint32, rmid, info uint8, payload []byte) uint64 {
	hdr := make([]byte, XLogRecordHeaderLen)
	binary.LittleEndian.PutUint32(hdr[0:], uint32(XLogRecordHeaderLen+len(payload)))
	binary.LittleEndian.PutUint32(hdr[4:], xid)
	binary.LittleEndian.PutUint64(hdr[8:], w.prev)
	hdr[16] = info
	hdr[17] = rmid
	buf := make([]byte, 0, len(payload)+20)
	buf = append(buf, payload...)
	buf = append(buf, hdr[:20]...)
	crc, cyc := w.card.CRC32C(buf)
	binary.LittleEndian.PutUint32(hdr[20:], crc)
	rec := append(hdr, payload...)
	for len(rec)%8 != 0 { // records are MAXALIGNed in the WAL stream
		rec = append(rec, 0)
	}
	lsn := w.lsn
	if w.f != nil {
		w.f.Write(rec)
	}
	w.prev = lsn
	w.lsn += uint64(len(rec))
	w.Records++
	w.Bytes += uint64(len(rec))
	w.CRCCycles += cyc
	return lsn
}

// Flush makes the WAL durable (XLogFlush) before a commit is acknowledged.
func (w *WAL) Flush() {
	if w.f != nil {
		w.f.Sync()
	}
}

// LSN returns the insert position.
func (w *WAL) LSN() uint64 { return w.lsn }

// VerifyWAL re-reads a WAL file written by this firmware and recomputes every
// xl_crc in software (hash/crc32 Castagnoli) to cross-check the card's block.
func VerifyWAL(r io.Reader) (records, bad int, err error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, 0, err
	}
	tab := crc32.MakeTable(crc32.Castagnoli)
	for pos := 0; pos+XLogRecordHeaderLen <= len(data); {
		tot := int(binary.LittleEndian.Uint32(data[pos:]))
		if tot < XLogRecordHeaderLen || pos+tot > len(data) {
			return records, bad, fmt.Errorf("bad record length %d at %d", tot, pos)
		}
		payload := data[pos+XLogRecordHeaderLen : pos+tot]
		c := crc32.Update(0, tab, payload)
		c = crc32.Update(c, tab, data[pos:pos+20])
		if c != binary.LittleEndian.Uint32(data[pos+20:]) {
			bad++
		}
		records++
		pos += (tot + 7) &^ 7
	}
	return records, bad, nil
}
