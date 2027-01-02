// Package heap implements the PostgreSQL heap page and tuple layout of REL_19_0:
// 8 KB pages with PageHeaderData and ItemIdData line pointers
// (src/include/storage/bufpage.h, itemid.h) and HeapTupleHeaderData tuples
// (src/include/access/htup_details.h), little-endian as on x86-64 and arm64.
package heap

import "encoding/binary"

// Page layout constants.
const (
	BlockSize      = 8192
	PageHeaderLen  = 24 // SizeOfPageHeaderData
	ItemIDLen      = 4
	TupleHeaderLen = 23 // offsetof(HeapTupleHeaderData, t_bits)
	MaxAlign       = 8
	LayoutVersion  = 4 // PG_PAGE_LAYOUT_VERSION
)

// Line pointer flags (itemid.h).
const (
	LPUnused   = 0
	LPNormal   = 1
	LPRedirect = 2
	LPDead     = 3
)

// t_infomask bits (htup_details.h:214-241).
const (
	HasNull        = 0x0001
	HasVarWidth    = 0x0002
	XmaxKeyshrLock = 0x0010
	ComboCID       = 0x0020
	XmaxExclLock   = 0x0040
	XmaxLockOnly   = 0x0080
	XminCommitted  = 0x0100
	XminInvalid    = 0x0200
	XminFrozen     = XminCommitted | XminInvalid
	XmaxCommitted  = 0x0400
	XmaxInvalid    = 0x0800
	XmaxIsMulti    = 0x1000
	Updated        = 0x2000
	MovedOff       = 0x4000
	MovedIn        = 0x8000
	LockMask       = 0x0050
)

// t_infomask2 bits.
const (
	NattsMask   = 0x07FF
	KeysUpdated = 0x2000
	HotUpdated  = 0x4000 // HEAP_HOT_UPDATED (htup_details.h)
	OnlyTuple   = 0x8000 // HEAP_ONLY_TUPLE
)

var le = binary.LittleEndian

// Align rounds x up to a multiple of a.
func Align(x, a int) int { return (x + a - 1) &^ (a - 1) }

// NewPage returns an initialized empty heap page (PageInit with no special space).
func NewPage() []byte {
	p := make([]byte, BlockSize)
	le.PutUint16(p[12:], PageHeaderLen)           // pd_lower
	le.PutUint16(p[14:], BlockSize)               // pd_upper
	le.PutUint16(p[16:], BlockSize)               // pd_special
	le.PutUint16(p[18:], BlockSize|LayoutVersion) // pd_pagesize_version
	return p
}

// Lower returns pd_lower.
func Lower(p []byte) int { return int(le.Uint16(p[12:])) }

// Upper returns pd_upper.
func Upper(p []byte) int { return int(le.Uint16(p[14:])) }

// SetLSN stores pd_lsn (xlogid in the high half, xrecoff in the low half).
// PruneXid is pd_prune_xid, the oldest xid that may have left a prunable tuple.
func PruneXid(p []byte) uint32 { return le.Uint32(p[20:]) }

// SetPrunable is PageSetPrunable (bufpage.h): keep the oldest such xid.
func SetPrunable(p []byte, xid uint32) {
	if old := PruneXid(p); old == 0 || int32(xid-old) < 0 {
		le.PutUint32(p[20:], xid)
	}
}

func SetLSN(p []byte, lsn uint64) {
	le.PutUint32(p[0:], uint32(lsn>>32))
	le.PutUint32(p[4:], uint32(lsn))
}

// LSN returns pd_lsn.
func LSN(p []byte) uint64 { return uint64(le.Uint32(p[0:]))<<32 | uint64(le.Uint32(p[4:])) }

// NumItems returns the number of line pointers (PageGetMaxOffsetNumber).
func NumItems(p []byte) int {
	l := Lower(p)
	if l <= PageHeaderLen {
		return 0
	}
	return (l - PageHeaderLen) / ItemIDLen
}

// ItemID returns the line pointer for offset number off (1-based).
func ItemID(p []byte, off int) (lpOff, flags, lpLen int) {
	v := le.Uint32(p[PageHeaderLen+ItemIDLen*(off-1):])
	return int(v & 0x7FFF), int(v>>15) & 3, int(v >> 17)
}

func setItemID(p []byte, off, lpOff, flags, lpLen int) {
	le.PutUint32(p[PageHeaderLen+ItemIDLen*(off-1):], uint32(lpOff)|uint32(flags)<<15|uint32(lpLen)<<17)
}

// FreeSpace is PageGetHeapFreeSpace without the MaxHeapTuplesPerPage check:
// room for one more line pointer and its tuple.
func FreeSpace(p []byte) int {
	f := Upper(p) - Lower(p) - ItemIDLen
	if f < 0 {
		return 0
	}
	return f
}

// AddItem places a tuple at the end of the free space (PageAddItemExtended) and
// returns its offset number, or 0 if it does not fit.
func AddItem(p []byte, tup []byte) int {
	size := Align(len(tup), MaxAlign)
	if FreeSpace(p) < size {
		return 0
	}
	off := NumItems(p) + 1
	upper := Upper(p) - size
	copy(p[upper:], tup)
	setItemID(p, off, upper, LPNormal, len(tup))
	le.PutUint16(p[12:], uint16(Lower(p)+ItemIDLen))
	le.PutUint16(p[14:], uint16(upper))
	return off
}

// Tuple returns the bytes of the tuple at offset off (aliasing the page).
func Tuple(p []byte, off int) []byte {
	o, _, n := ItemID(p, off)
	return p[o : o+n]
}

// Header field accessors on a tuple slice.
func Xmin(t []byte) uint32            { return le.Uint32(t[0:]) }
func Xmax(t []byte) uint32            { return le.Uint32(t[4:]) }
func Cid(t []byte) uint32             { return le.Uint32(t[8:]) }
func Infomask(t []byte) uint16        { return le.Uint16(t[20:]) }
func Infomask2(t []byte) uint16       { return le.Uint16(t[18:]) }
func Hoff(t []byte) int               { return int(t[22]) }
func SetXmax(t []byte, x uint32)      { le.PutUint32(t[4:], x) }
func SetCid(t []byte, c uint32)       { le.PutUint32(t[8:], c) }
func SetInfomask(t []byte, m uint16)  { le.PutUint16(t[20:], m) }
func SetInfomask2(t []byte, m uint16) { le.PutUint16(t[18:], m) }

// Ctid returns t_ctid as (block, offset).
func Ctid(t []byte) (uint32, uint16) {
	return uint32(le.Uint16(t[12:]))<<16 | uint32(le.Uint16(t[14:])), le.Uint16(t[16:])
}

// SetCtid stores t_ctid.
func SetCtid(t []byte, blk uint32, off uint16) {
	le.PutUint16(t[12:], uint16(blk>>16))
	le.PutUint16(t[14:], uint16(blk))
	le.PutUint16(t[16:], off)
}
