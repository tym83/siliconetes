package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tym83/siliconetes/pkg/kvcard"
)

const serverVersion = "9.2.2" // the Valkey release whose semantics the card follows

// Instance is one Valkey endpoint on its own card.
type Instance struct {
	Name     string
	Store    *kvcard.Store
	Password string // empty: no AUTH required
	Port     int
	ln       net.Listener
	start    time.Time

	clients   atomic.Int64
	conns     atomic.Int64
	cmds      atomic.Int64
	hits      atomic.Int64
	misses    atomic.Int64
	expired   atomic.Int64
	nextID    atomic.Int64
	TraceCmds bool // log every engine command with its clocks

	mu       sync.Mutex
	perCmd   map[string]*cmdStat // by command name
	cardLock sync.Mutex          // serializes commands that issue several engine commands (MSET)
}

type cmdStat struct {
	calls, engineCycles, engineCmds uint64
	usec                            int64
}

func newInstance(name string, st *kvcard.Store, port int) *Instance {
	return &Instance{Name: name, Store: st, Port: port, start: time.Now(), perCmd: map[string]*cmdStat{}}
}

func serve(ln net.Listener, in *Instance) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go in.handle(c)
	}
}

type client struct {
	in     *Instance
	id     int64
	name   string
	authed bool
	w      *writer
	// engine clocks spent by the current command
	cycles, ecmds uint64
}

func (in *Instance) handle(conn net.Conn) {
	defer conn.Close()
	in.clients.Add(1)
	in.conns.Add(1)
	defer in.clients.Add(-1)
	cl := &client{in: in, id: in.nextID.Add(1), authed: in.Password == "",
		w: &writer{w: bufio.NewWriterSize(conn, 64<<10), proto: 2}}
	rd := &reader{r: bufio.NewReaderSize(conn, 64<<10)}
	for {
		args, err := rd.command()
		if err != nil {
			if errors.Is(err, errProto) {
				cl.w.err("ERR " + err.Error())
				cl.w.w.Flush()
			}
			return
		}
		if len(args) == 0 {
			continue
		}
		quit := cl.dispatch(args)
		// flush when the client has sent nothing more (pipelining batches replies)
		if rd.r.Buffered() == 0 || quit {
			if err := cl.w.w.Flush(); err != nil {
				return
			}
		}
		if quit {
			return
		}
	}
}

// engine wraps a store call so that the clocks of the engine commands it
// issued are added to the client's per-command counters.
func (cl *client) note() {
	cl.cycles += cl.in.Store.LastCycles
	cl.ecmds++
}

func lower(b []byte) string { return strings.ToLower(string(b)) }

func (cl *client) dispatch(args [][]byte) (quit bool) {
	in := cl.in
	name := lower(args[0])
	w := cl.w
	in.cmds.Add(1)
	t0 := time.Now()
	cl.cycles, cl.ecmds = 0, 0
	if !cl.authed && name != "auth" && name != "hello" && name != "quit" {
		w.err("NOAUTH Authentication required.")
		return false
	}
	switch name {
	case "set", "get", "del", "unlink", "exists", "incr", "decr", "incrby", "decrby", "expire", "pexpire",
		"expireat", "pexpireat", "ttl", "pttl", "persist", "keys", "scan", "dbsize", "flushdb", "flushall",
		"mget", "mset", "msetnx", "setnx", "setex", "psetex", "getdel", "getex", "type", "strlen", "append":
		in.cardLock.Lock()
		cl.keyCommand(name, args)
		in.cardLock.Unlock()
	default:
		quit = cl.serverCommand(name, args)
	}
	in.mu.Lock()
	cs := in.perCmd[name]
	if cs == nil {
		cs = &cmdStat{}
		in.perCmd[name] = cs
	}
	cs.calls++
	cs.engineCycles += cl.cycles
	cs.engineCmds += cl.ecmds
	cs.usec += time.Since(t0).Microseconds()
	in.mu.Unlock()
	if in.TraceCmds && cl.ecmds > 0 {
		log.Printf("trace %s: %s engine_cmds=%d cycles=%d", in.Name, strings.ToUpper(name), cl.ecmds, cl.cycles)
	}
	return quit
}

func wrongArgs(w *writer, name string) {
	w.err(fmt.Sprintf("ERR wrong number of arguments for '%s' command", name))
}

func (cl *client) storeErr(err error) {
	switch err {
	case kvcard.ErrNotInt:
		cl.w.err("ERR value is not an integer or out of range")
	case kvcard.ErrOverflow:
		cl.w.err("ERR increment or decrement would overflow")
	case kvcard.ErrOOM:
		cl.w.err("OOM command not allowed when used memory > 'maxmemory'.")
	default:
		cl.w.err("ERR " + err.Error())
	}
}

func parseInt(b []byte) (int64, bool) { return kvcard.String2ll(b) }

func (cl *client) get(k []byte) ([]byte, bool, error) {
	v, ok, err := cl.in.Store.Get(k)
	cl.note()
	if ok {
		cl.in.hits.Add(1)
	} else if err == nil {
		cl.in.misses.Add(1)
	}
	return v, ok, err
}

func (cl *client) keyCommand(name string, args [][]byte) {
	in, w, st := cl.in, cl.w, cl.in.Store
	argc := len(args)
	switch name {
	case "get":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		v, ok, err := cl.get(args[1])
		switch {
		case err != nil:
			cl.storeErr(err)
		case !ok:
			w.null()
		default:
			w.bulk(v)
		}
	case "strlen":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		v, _, err := cl.get(args[1])
		if err != nil {
			cl.storeErr(err)
			return
		}
		w.int(int64(len(v)))
	case "type":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		_, ok, err := cl.get(args[1])
		if err != nil {
			cl.storeErr(err)
		} else if ok {
			w.simple("string")
		} else {
			w.simple("none")
		}
	case "set":
		cl.set(args)
	case "setnx":
		if argc != 3 {
			wrongArgs(w, name)
			return
		}
		ok, _, _, err := st.Set(args[1], args[2], kvcard.SetOpts{NX: true})
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		w.int(b2i(ok))
	case "setex", "psetex":
		if argc != 4 {
			wrongArgs(w, name)
			return
		}
		n, ok := parseInt(args[2])
		if !ok {
			w.err("ERR value is not an integer or out of range")
			return
		}
		if n <= 0 || (name == "setex" && n > math.MaxInt64/1000) {
			w.err(fmt.Sprintf("ERR invalid expire time in '%s' command", name))
			return
		}
		if name == "setex" {
			n *= 1000
		}
		_, _, _, err := st.Set(args[1], args[3], kvcard.SetOpts{ExpAt: st.Now() + n})
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		w.simple("OK")
	case "append":
		if argc != 3 {
			wrongArgs(w, name)
			return
		}
		v, _, err := cl.get(args[1])
		if err != nil {
			cl.storeErr(err)
			return
		}
		nv := append(append([]byte(nil), v...), args[2]...)
		if _, _, _, err := st.Set(args[1], nv, kvcard.SetOpts{KeepTTL: true}); err != nil {
			cl.storeErr(err)
			return
		}
		cl.note()
		w.int(int64(len(nv)))
	case "getdel":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		v, ok, err := cl.get(args[1])
		if err != nil {
			cl.storeErr(err)
			return
		}
		if !ok {
			w.null()
			return
		}
		st.Del(args[1])
		cl.note()
		w.bulk(v)
	case "getex":
		cl.getex(args)
	case "del", "unlink", "exists":
		if argc < 2 {
			wrongArgs(w, name)
			return
		}
		var n int64
		for _, k := range args[1:] {
			var ok bool
			var err error
			if name == "exists" {
				_, ok, err = cl.get(k)
			} else {
				ok, err = st.Del(k)
				cl.note()
			}
			if err != nil {
				cl.storeErr(err)
				return
			}
			n += b2i(ok)
		}
		w.int(n)
	case "incr", "decr", "incrby", "decrby":
		var d int64 = 1
		switch name {
		case "incr", "decr":
			if argc != 2 {
				wrongArgs(w, name)
				return
			}
		default:
			if argc != 3 {
				wrongArgs(w, name)
				return
			}
			var ok bool
			if d, ok = parseInt(args[2]); !ok {
				w.err("ERR value is not an integer or out of range")
				return
			}
		}
		if name == "decr" || name == "decrby" {
			if d == math.MinInt64 {
				w.err("ERR decrement would overflow")
				return
			}
			d = -d
		}
		v, err := st.IncrBy(args[1], d)
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		w.int(v)
	case "expire", "pexpire", "expireat", "pexpireat":
		cl.expire(name, args)
	case "persist":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		_, had, err := st.ExpireAt(args[1], 0)
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		w.int(b2i(had))
	case "ttl", "pttl":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		t, err := st.PTTL(args[1])
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		if t >= 0 && name == "ttl" {
			t = (t + 500) / 1000 // ttlGenericCommand rounds to the nearest second
		}
		w.int(t)
	case "mget":
		if argc < 2 {
			wrongArgs(w, name)
			return
		}
		w.array(argc - 1)
		for _, k := range args[1:] {
			v, ok, err := cl.get(k)
			if err != nil || !ok {
				w.null()
			} else {
				w.bulk(v)
			}
		}
	case "mset", "msetnx":
		if argc < 3 || argc%2 == 0 {
			wrongArgs(w, name)
			return
		}
		if name == "msetnx" {
			for i := 1; i < argc; i += 2 {
				_, ok, err := cl.get(args[i])
				if err != nil {
					cl.storeErr(err)
					return
				}
				if ok {
					w.int(0)
					return
				}
			}
		}
		for i := 1; i < argc; i += 2 {
			if _, _, _, err := st.Set(args[i], args[i+1], kvcard.SetOpts{}); err != nil {
				cl.storeErr(err)
				return
			}
			cl.note()
		}
		if name == "msetnx" {
			w.int(1)
		} else {
			w.simple("OK")
		}
	case "keys":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		ks, err := st.Keys()
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		var out [][]byte
		allkeys := string(args[1]) == "*" // keysCommand, src/db.c:995: "*" also lists the empty key
		for _, k := range ks {
			if allkeys || globMatch(args[1], k) {
				out = append(out, k)
			}
		}
		w.array(len(out))
		for _, k := range out {
			w.bulk(k)
		}
	case "scan":
		cl.scan(args)
	case "dbsize":
		if argc != 1 {
			wrongArgs(w, name)
			return
		}
		w.int(int64(st.DBSize()))
	case "flushdb", "flushall":
		if argc > 2 || (argc == 2 && lower(args[1]) != "async" && lower(args[1]) != "sync") {
			w.err("ERR syntax error")
			return
		}
		st.Flush()
		cl.note()
		w.simple("OK")
	}
	_ = in
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// set implements SET key value [NX|XX] [GET] [EX s|PX ms|EXAT s|PXAT ms|KEEPTTL]
// with the option checks of parseExtendedStringArgumentsOrReply (src/t_string.c).
func (cl *client) set(args [][]byte) {
	w, st := cl.w, cl.in.Store
	if len(args) < 3 {
		wrongArgs(w, "set")
		return
	}
	var o kvcard.SetOpts
	var get bool
	var unit string
	var expv int64
	for i := 3; i < len(args); i++ {
		a := strings.ToUpper(string(args[i]))
		next := i+1 < len(args)
		switch {
		case a == "NX" && !o.XX:
			o.NX = true
		case a == "XX" && !o.NX:
			o.XX = true
		case a == "GET":
			get = true
		case a == "KEEPTTL" && unit == "":
			o.KeepTTL = true
		case (a == "EX" || a == "PX" || a == "EXAT" || a == "PXAT") && unit == "" && !o.KeepTTL && next:
			unit = a
			i++
			v, ok := parseInt(args[i])
			if !ok {
				w.err("ERR value is not an integer or out of range")
				return
			}
			expv = v
		default:
			w.err("ERR syntax error")
			return
		}
	}
	if unit != "" {
		ms := expv
		if expv <= 0 || ((unit == "EX" || unit == "EXAT") && expv > math.MaxInt64/1000) {
			w.err("ERR invalid expire time in 'set' command")
			return
		}
		if unit == "EX" || unit == "EXAT" {
			ms = expv * 1000
		}
		if unit == "EX" || unit == "PX" {
			ms += st.Now()
		}
		o.ExpAt = ms
	}
	if o.ExpAt != 0 && o.ExpAt <= st.Now() {
		// an absolute time in the past: Valkey writes nothing and deletes the key
		var old []byte
		var had bool
		if get {
			old, had, _ = cl.get(args[1])
		}
		st.Del(args[1])
		cl.note()
		if get {
			if had {
				w.bulk(old)
			} else {
				w.null()
			}
		} else {
			w.simple("OK")
		}
		return
	}
	ok, old, had, err := st.Set(args[1], args[2], o)
	cl.note()
	if err != nil {
		cl.storeErr(err)
		return
	}
	switch {
	case get && had:
		w.bulk(old)
	case get:
		w.null()
	case ok:
		w.simple("OK")
	default:
		w.null()
	}
}

// getex implements GETEX key [EX s|PX ms|EXAT s|PXAT ms|PERSIST].
func (cl *client) getex(args [][]byte) {
	w, st := cl.w, cl.in.Store
	if len(args) < 2 {
		wrongArgs(w, "getex")
		return
	}
	var at int64 = -1
	persist := false
	if len(args) > 2 {
		a := strings.ToUpper(string(args[2]))
		switch {
		case a == "PERSIST" && len(args) == 3:
			persist = true
		case (a == "EX" || a == "PX" || a == "EXAT" || a == "PXAT") && len(args) == 4:
			v, ok := parseInt(args[3])
			if !ok {
				w.err("ERR value is not an integer or out of range")
				return
			}
			if v <= 0 {
				w.err("ERR invalid expire time in 'getex' command")
				return
			}
			if a == "EX" || a == "EXAT" {
				v *= 1000
			}
			if a == "EX" || a == "PX" {
				v += st.Now()
			}
			at = v
		default:
			w.err("ERR syntax error")
			return
		}
	}
	v, ok, err := cl.get(args[1])
	if err != nil {
		cl.storeErr(err)
		return
	}
	if !ok {
		w.null()
		return
	}
	if persist {
		st.ExpireAt(args[1], 0)
		cl.note()
	} else if at >= 0 {
		st.ExpireAt(args[1], at)
		cl.note()
	}
	w.bulk(v)
}

// expire implements EXPIRE/PEXPIRE/EXPIREAT/PEXPIREAT key time [NX|XX|GT|LT].
func (cl *client) expire(name string, args [][]byte) {
	w, st := cl.w, cl.in.Store
	if len(args) < 3 || len(args) > 4 {
		wrongArgs(w, name)
		return
	}
	v, ok := parseInt(args[2])
	if !ok {
		w.err("ERR value is not an integer or out of range")
		return
	}
	var at int64
	sec := name == "expire" || name == "expireat"
	if sec {
		if v > math.MaxInt64/1000 || v < math.MinInt64/1000 {
			w.err(fmt.Sprintf("ERR invalid expire time in '%s' command", name))
			return
		}
		v *= 1000
	}
	if name == "expire" || name == "pexpire" {
		now := st.Now()
		if v > 0 && now > math.MaxInt64-v {
			w.err(fmt.Sprintf("ERR invalid expire time in '%s' command", name))
			return
		}
		at = now + v
	} else {
		at = v
	}
	if len(args) == 4 {
		flag := strings.ToUpper(string(args[3]))
		if flag != "NX" && flag != "XX" && flag != "GT" && flag != "LT" {
			w.err("ERR Unsupported option " + string(args[3]))
			return
		}
		cur, err := st.PTTL(args[1])
		cl.note()
		if err != nil {
			cl.storeErr(err)
			return
		}
		if cur == -2 {
			w.int(0)
			return
		}
		curAt := int64(-1)
		if cur >= 0 {
			curAt = st.Now() + cur
		}
		skip := false
		switch flag {
		case "NX":
			skip = curAt != -1
		case "XX":
			skip = curAt == -1
		case "GT": // no expiry counts as infinite
			skip = curAt == -1 || at <= curAt
		case "LT":
			skip = curAt != -1 && at >= curAt
		}
		if skip {
			w.int(0)
			return
		}
	}
	if at <= 0 {
		at = 1 // any time in the past deletes the key; 0 would mean "no expiry" on the card
	}
	existed, _, err := st.ExpireAt(args[1], at)
	cl.note()
	if err != nil {
		cl.storeErr(err)
		return
	}
	w.int(b2i(existed))
}

// scan implements SCAN cursor [MATCH pattern] [COUNT count] [TYPE type]. The
// cursor is a slot index of the card's table. Entries do not move between
// SCAN calls (deletes leave tombstones in place), so every key present for the
// whole iteration is returned, unless the firmware rebuilds the table in
// between (Store.maybeRehash, only when tombstones pile up), which moves keys. COUNT is the number of keys wanted; the
// engine walks 4*COUNT slots per command until it has them.
func (cl *client) scan(args [][]byte) {
	w, st := cl.w, cl.in.Store
	if len(args) < 2 {
		wrongArgs(w, "scan")
		return
	}
	cur, err := strconv.ParseUint(string(args[1]), 10, 64)
	if err != nil {
		w.err("ERR invalid cursor")
		return
	}
	var pat []byte
	count := 10
	typ := ""
	for i := 2; i < len(args); i++ {
		a := strings.ToUpper(string(args[i]))
		if i+1 >= len(args) {
			w.err("ERR syntax error")
			return
		}
		i++
		switch a {
		case "MATCH":
			pat = args[i]
		case "COUNT":
			n, ok := parseInt(args[i])
			if !ok {
				w.err("ERR value is not an integer or out of range")
				return
			}
			if n < 1 {
				w.err("ERR syntax error")
				return
			}
			count = int(min(n, int64(kvcard.Slots)))
		case "TYPE":
			typ = strings.ToLower(string(args[i]))
		default:
			w.err("ERR syntax error")
			return
		}
	}
	var keys [][]byte
	next := uint32(cur)
	if cur >= kvcard.Slots {
		next = 0
	} else {
		found, walked := 0, 0
		for {
			var es []kvcard.ScanEntry
			next, es, err = st.Scan(next, 4*count)
			cl.note()
			if err != nil {
				cl.storeErr(err)
				return
			}
			for _, e := range es {
				found++
				if pat != nil && string(pat) != "*" && !globMatch(pat, e.Key) { // src/db.c:1225
					continue
				}
				if typ != "" && typ != "string" {
					continue
				}
				keys = append(keys, e.Key)
			}
			walked += 4 * count
			// like dictScan, bound the work of one call: at least 16384 slots
			if next == 0 || found >= count || walked >= max(16384, 4*count) {
				break
			}
		}
	}
	w.array(2)
	w.bulkStr(strconv.FormatUint(uint64(next), 10))
	w.array(len(keys))
	for _, k := range keys {
		w.bulk(k)
	}
}

func (cl *client) serverCommand(name string, args [][]byte) (quit bool) {
	in, w := cl.in, cl.w
	argc := len(args)
	switch name {
	case "ping":
		switch argc {
		case 1:
			w.simple("PONG")
		case 2:
			w.bulk(args[1])
		default:
			wrongArgs(w, name)
		}
	case "echo":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		w.bulk(args[1])
	case "quit":
		w.simple("OK")
		return true
	case "auth":
		var pw []byte
		switch argc {
		case 2:
			pw = args[1]
		case 3:
			if lower(args[1]) != "default" {
				w.err("WRONGPASS invalid username-password pair or user is disabled.")
				return
			}
			pw = args[2]
		default:
			wrongArgs(w, name)
			return
		}
		if in.Password == "" {
			w.err("ERR AUTH <password> called without any password configured for the default user. Are you sure your configuration is correct?")
			return
		}
		if string(pw) != in.Password {
			w.err("WRONGPASS invalid username-password pair or user is disabled.")
			return
		}
		cl.authed = true
		w.simple("OK")
	case "hello":
		cl.hello(args)
	case "select":
		if argc != 2 {
			wrongArgs(w, name)
			return
		}
		n, ok := parseInt(args[1])
		if !ok {
			w.err("ERR value is not an integer or out of range")
		} else if n != 0 {
			w.err("ERR DB index is out of range")
		} else {
			w.simple("OK")
		}
	case "client":
		if argc < 2 {
			wrongArgs(w, name)
			return
		}
		switch lower(args[1]) {
		case "setname":
			if argc != 3 {
				wrongArgs(w, "client|setname")
				return
			}
			cl.name = string(args[2])
			w.simple("OK")
		case "getname":
			if cl.name == "" {
				w.null()
			} else {
				w.bulkStr(cl.name)
			}
		case "id":
			w.int(cl.id)
		case "setinfo":
			w.simple("OK")
		default:
			w.err("ERR unknown subcommand '" + string(args[1]) + "'. Try CLIENT HELP.")
		}
	case "command":
		// valkey-cli asks for COMMAND DOCS to build its hints; an empty reply is valid
		if argc >= 2 && lower(args[1]) == "count" {
			w.int(0)
		} else {
			w.array(0)
		}
	case "config":
		if argc >= 3 && lower(args[1]) == "get" {
			cl.configGet(string(args[2]))
		} else if argc >= 2 && lower(args[1]) == "set" {
			w.err("ERR CONFIG SET is not supported by the card")
		} else {
			w.err("ERR unknown subcommand or wrong number of arguments for 'config' command")
		}
	case "cluster":
		if argc == 3 && lower(args[1]) == "keyslot" {
			slot, cyc := in.Store.KeySlot(args[2])
			cl.cycles += cyc
			cl.ecmds++
			w.int(int64(slot))
		} else if argc >= 2 && lower(args[1]) == "keyslot" {
			wrongArgs(w, "cluster|keyslot")
		} else {
			w.err("ERR This instance has cluster support disabled")
		}
	case "info":
		w.verbatim(in.info(args[1:]))
	case "time":
		now := time.Now()
		w.array(2)
		w.bulkStr(strconv.FormatInt(now.Unix(), 10))
		w.bulkStr(strconv.FormatInt(int64(now.Nanosecond()/1000), 10))
	default:
		var sb []string
		for _, a := range args[1:] {
			sb = append(sb, "'"+string(a)+"'")
		}
		w.err(fmt.Sprintf("ERR unknown command '%s', with args beginning with: %s", string(args[0]), strings.Join(sb, " ")))
	}
	return false
}

func (cl *client) configGet(pat string) {
	cfg := map[string]string{"save": "", "appendonly": "no", "databases": "1",
		"maxmemory": strconv.Itoa(kvcard.HeapWords * 8), "maxmemory-policy": "noeviction"}
	var ks []string
	for k := range cfg {
		if globMatch([]byte(pat), []byte(k)) {
			ks = append(ks, k)
		}
	}
	sort.Strings(ks)
	cl.w.mapLen(len(ks))
	for _, k := range ks {
		cl.w.bulkStr(k)
		cl.w.bulkStr(cfg[k])
	}
}

// hello implements HELLO [protover [AUTH username password] [SETNAME name]].
func (cl *client) hello(args [][]byte) {
	w := cl.w
	proto := w.proto
	if len(args) >= 2 {
		v, ok := parseInt(args[1])
		if !ok {
			w.err("ERR Protocol version is not an integer or out of range")
			return
		}
		if v != 2 && v != 3 {
			w.err("NOPROTO unsupported protocol version")
			return
		}
		proto = int(v)
	}
	for i := 2; i < len(args); i++ {
		switch lower(args[i]) {
		case "auth":
			if i+2 >= len(args) {
				w.err("ERR Syntax error in HELLO option 'auth'")
				return
			}
			if cl.in.Password == "" || lower(args[i+1]) != "default" || string(args[i+2]) != cl.in.Password {
				w.err("WRONGPASS invalid username-password pair or user is disabled.")
				return
			}
			cl.authed = true
			i += 2
		case "setname":
			if i+1 >= len(args) {
				w.err("ERR Syntax error in HELLO option 'setname'")
				return
			}
			cl.name = string(args[i+1])
			i++
		default:
			w.err("ERR Syntax error in HELLO option '" + string(args[i]) + "'")
			return
		}
	}
	if !cl.authed {
		w.err("NOAUTH HELLO must be called with the client already authenticated, otherwise the HELLO <proto> AUTH <user> <pass> option can be used to authenticate the client and select the RESP protocol version at the same time")
		return
	}
	w.proto = proto
	w.mapLen(7)
	w.bulkStr("server")
	w.bulkStr("valkey")
	w.bulkStr("version")
	w.bulkStr(serverVersion)
	w.bulkStr("proto")
	w.int(int64(proto))
	w.bulkStr("id")
	w.int(cl.id)
	w.bulkStr("mode")
	w.bulkStr("standalone")
	w.bulkStr("role")
	w.bulkStr("master")
	w.bulkStr("modules")
	w.array(0)
}

// info renders INFO; the siliconetes section reports the card: RTL clocks per
// engine command and per client command, probes, occupancy.
func (in *Instance) info(sections [][]byte) string {
	want := map[string]bool{}
	for _, s := range sections {
		want[lower(s)] = true
	}
	all := len(want) == 0 || want["all"] || want["everything"] || want["default"]
	var b bytes.Buffer
	sec := func(name string) bool {
		if all || want[name] {
			if b.Len() > 0 {
				b.WriteString("\r\n")
			}
			return true
		}
		return false
	}
	st := in.Store.Card().Stats()
	if sec("server") {
		fmt.Fprintf(&b, "# Server\r\nvalkey_version:%s\r\nserver_name:siliconetes-kvcard\r\nredis_mode:standalone\r\nvalkey_mode:standalone\r\nos:none (Verilated RTL card model)\r\nprocess_id:%d\r\ntcp_port:%d\r\nuptime_in_seconds:%d\r\n",
			serverVersion, os.Getpid(), in.Port, int(time.Since(in.start).Seconds()))
	}
	if sec("clients") {
		fmt.Fprintf(&b, "# Clients\r\nconnected_clients:%d\r\n", in.clients.Load())
	}
	if sec("memory") {
		fmt.Fprintf(&b, "# Memory\r\nmaxmemory:%d\r\nmaxmemory_policy:noeviction\r\ncard_slot_table_slots:%d\r\ncard_key_heap_bytes:%d\r\n",
			kvcard.HeapWords*8, kvcard.Slots, kvcard.HeapWords*8)
	}
	if sec("stats") {
		fmt.Fprintf(&b, "# Stats\r\ntotal_connections_received:%d\r\ntotal_commands_processed:%d\r\nkeyspace_hits:%d\r\nkeyspace_misses:%d\r\n",
			in.conns.Load(), in.cmds.Load(), in.hits.Load(), in.misses.Load())
	}
	if sec("keyspace") {
		b.WriteString("# Keyspace\r\n")
		if st.Live > 0 {
			fmt.Fprintf(&b, "db0:keys=%d\r\n", st.Live)
		}
	}
	if sec("siliconetes") {
		b.WriteString("# Siliconetes\r\n")
		fmt.Fprintf(&b, "card_model:Verilated rtl/kvcard (kv_probe, crc16_slot)\r\ncard_cycles_total:%d\r\ncard_live_slots:%d\r\ncard_tombstones:%d\r\ncard_rehashes:%d\r\ncard_probes_total:%d\r\ncard_key_bytes_streamed:%d\r\n",
			st.Cycles, st.Live, st.Tombs, in.Store.Rehashes, st.Probes, st.KeyBytes)
		for op := 0; op < 7; op++ {
			if st.Cmds[op] == 0 {
				continue
			}
			fmt.Fprintf(&b, "engine_%s:calls=%d,cycles=%d,cycles_per_call=%.2f\r\n", strings.ToLower(kvcard.OpNames[op]),
				st.Cmds[op], st.CmdCycles[op], float64(st.CmdCycles[op])/float64(st.Cmds[op]))
		}
		if st.KeySlotCmds > 0 {
			fmt.Fprintf(&b, "engine_keyslot:calls=%d,cycles=%d,cycles_per_call=%.2f\r\n", st.KeySlotCmds, st.KeySlotCycles,
				float64(st.KeySlotCycles)/float64(st.KeySlotCmds))
		}
		if st.HeapReadWords > 0 {
			fmt.Fprintf(&b, "engine_key_read:words=%d,cycles=%d\r\n", st.HeapReadWords, st.HeapReadCycles)
		}
		in.mu.Lock()
		var names []string
		for n := range in.perCmd {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			c := in.perCmd[n]
			if c.engineCmds == 0 {
				continue
			}
			fmt.Fprintf(&b, "cmdstat_card_%s:calls=%d,engine_cmds=%d,card_cycles=%d,card_cycles_per_call=%.2f\r\n",
				n, c.calls, c.engineCmds, c.engineCycles, float64(c.engineCycles)/float64(c.calls))
		}
		in.mu.Unlock()
	}
	return b.String()
}

var _ = io.EOF
