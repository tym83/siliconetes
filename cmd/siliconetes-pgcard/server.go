package main

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/tym83/siliconetes/pkg/pgcard/heap"
	"github.com/tym83/siliconetes/pkg/pgcard/sql"
)

// serve accepts PostgreSQL protocol connections for one instance.
func serve(ln net.Listener, inst *Instance) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			if err := handleConn(c, inst); err != nil && !errors.Is(err, io.EOF) {
				log.Printf("%s: connection %s: %v", inst.Name, c.RemoteAddr(), err)
			}
		}()
	}
}

type conn struct {
	be      *pgproto3.Backend
	sess    *sql.Session
	stmts   map[string]*sql.Plan
	portals map[string]*portal
}

type portal struct {
	plan    *sql.Plan
	params  []sql.Value
	formats []int16
	done    *sql.Result // executed result (Describe on a portal does not run it)
}

func fatal(be *pgproto3.Backend, code, msg string) error {
	be.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: msg})
	be.Flush()
	return fmt.Errorf("%s", msg)
}

func handleConn(nc net.Conn, inst *Instance) error {
	be := pgproto3.NewBackend(nc, nc)
	var sm *pgproto3.StartupMessage
	for sm == nil {
		m, err := be.ReceiveStartupMessage()
		if err != nil {
			return err
		}
		switch m := m.(type) {
		case *pgproto3.SSLRequest, *pgproto3.GSSEncRequest:
			if _, err := nc.Write([]byte{'N'}); err != nil {
				return err
			}
		case *pgproto3.CancelRequest:
			return nil // queries run to completion; cancel is accepted and ignored
		case *pgproto3.StartupMessage:
			sm = m
		}
	}
	user := sm.Parameters["user"]
	dbName := sm.Parameters["database"]
	if dbName == "" {
		dbName = user
	}
	e := inst.Engine
	e.Mu.Lock()
	u := e.Users[user]
	db := e.DBs[dbName]
	e.Mu.Unlock()
	if u == nil {
		return fatal(be, "28000", fmt.Sprintf("role \"%s\" does not exist", user))
	}
	if u.Password != "" {
		be.Send(&pgproto3.AuthenticationCleartextPassword{})
		be.Flush()
		be.SetAuthType(pgproto3.AuthTypeCleartextPassword)
		m, err := be.Receive()
		if err != nil {
			return err
		}
		pm, ok := m.(*pgproto3.PasswordMessage)
		if !ok || pm.Password != u.Password {
			return fatal(be, "28P01", fmt.Sprintf("password authentication failed for user \"%s\"", user))
		}
	}
	if db == nil {
		return fatal(be, "3D000", fmt.Sprintf("database \"%s\" does not exist", dbName))
	}
	ok, readOnly := u.Access(dbName)
	if !ok {
		return fatal(be, "42501", fmt.Sprintf("permission denied for database \"%s\"", dbName))
	}
	be.Send(&pgproto3.AuthenticationOk{})
	if sm.ProtocolVersion != pgproto3.ProtocolVersion30 && sm.ProtocolVersion != pgproto3.ProtocolVersion32 {
		be.Send(&pgproto3.NegotiateProtocolVersion{NewestMinorProtocol: 2})
	}
	sess := sql.NewSession(e, db, user, readOnly)
	params := [][2]string{
		{"server_version", sql.ServerVersion}, {"server_encoding", "UTF8"}, {"client_encoding", "UTF8"},
		{"DateStyle", "ISO, MDY"}, {"integer_datetimes", "on"}, {"standard_conforming_strings", "on"},
		{"TimeZone", "UTC"}, {"IntervalStyle", "postgres"}, {"is_superuser", onOff(u.Super)},
		{"session_authorization", user}, {"application_name", sm.Parameters["application_name"]},
		{"default_transaction_read_only", onOff(readOnly)}, {"in_hot_standby", "off"},
	}
	for _, p := range params {
		be.Send(&pgproto3.ParameterStatus{Name: p[0], Value: p[1]})
	}
	keyLen := 4
	if sm.ProtocolVersion == pgproto3.ProtocolVersion32 {
		keyLen = 32 // protocol 3.2: variable-length cancel key
	}
	key := make([]byte, keyLen)
	rand.Read(key)
	be.Send(&pgproto3.BackendKeyData{ProcessID: uint32(sess.PID()), SecretKey: key})
	be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if err := be.Flush(); err != nil {
		return err
	}
	defer sess.Close()
	c := &conn{be: be, sess: sess, stmts: map[string]*sql.Plan{}, portals: map[string]*portal{}}
	return c.loop()
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func (c *conn) loop() error {
	skipToSync := false
	for {
		m, err := c.be.Receive()
		if err != nil {
			return err
		}
		if skipToSync {
			if _, ok := m.(*pgproto3.Sync); !ok {
				continue
			}
			skipToSync = false
		}
		switch m := m.(type) {
		case *pgproto3.Query:
			c.simpleQuery(m.String)
		case *pgproto3.Parse:
			p, err := c.sess.PrepareQuery(m.Query)
			if err != nil {
				c.sendErr(err)
				skipToSync = true
				continue
			}
			for i, oid := range m.ParameterOIDs {
				if oid != 0 {
					for len(p.ParamTypes) <= i {
						p.ParamTypes = append(p.ParamTypes, 0)
					}
					p.ParamTypes[i] = oid
				}
			}
			c.stmts[m.Name] = p
			c.be.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Bind:
			p := c.stmts[m.PreparedStatement]
			if p == nil {
				c.sendErr(&sql.Error{Severity: "ERROR", Code: "26000", Msg: fmt.Sprintf("prepared statement \"%s\" does not exist", m.PreparedStatement)})
				skipToSync = true
				continue
			}
			vals, err := decodeParams(p.ParamTypes, m.ParameterFormatCodes, m.Parameters)
			if err != nil {
				c.sendErr(err)
				skipToSync = true
				continue
			}
			c.portals[m.DestinationPortal] = &portal{plan: p, params: vals, formats: m.ResultFormatCodes}
			c.be.Send(&pgproto3.BindComplete{})
		case *pgproto3.Describe:
			if m.ObjectType == 'S' {
				p := c.stmts[m.Name]
				if p == nil {
					c.sendErr(&sql.Error{Severity: "ERROR", Code: "26000", Msg: fmt.Sprintf("prepared statement \"%s\" does not exist", m.Name)})
					skipToSync = true
					continue
				}
				pt := make([]uint32, len(p.ParamTypes))
				for i, t := range p.ParamTypes {
					pt[i] = t
					if t == 0 {
						pt[i] = heap.TextOID
						p.ParamTypes[i] = heap.TextOID
					}
				}
				c.be.Send(&pgproto3.ParameterDescription{ParameterOIDs: pt})
				c.sendRowDesc(p.Cols, nil)
			} else {
				pr := c.portals[m.Name]
				if pr == nil {
					c.sendErr(&sql.Error{Severity: "ERROR", Code: "34000", Msg: fmt.Sprintf("portal \"%s\" does not exist", m.Name)})
					skipToSync = true
					continue
				}
				c.sendRowDesc(pr.plan.Cols, pr.formats)
			}
		case *pgproto3.Execute:
			pr := c.portals[m.Portal]
			if pr == nil {
				c.sendErr(&sql.Error{Severity: "ERROR", Code: "34000", Msg: fmt.Sprintf("portal \"%s\" does not exist", m.Portal)})
				skipToSync = true
				continue
			}
			r, err := c.sess.Run(pr.plan, pr.params)
			if r != nil {
				c.sendNotices(r.Notices)
			}
			if err != nil {
				c.sendErr(err)
				skipToSync = true
				continue
			}
			if r.Tag == "" && r.Cols == nil {
				c.be.Send(&pgproto3.EmptyQueryResponse{})
				continue
			}
			c.sendRows(r, pr.formats)
			c.be.Send(&pgproto3.CommandComplete{CommandTag: []byte(r.Tag)})
		case *pgproto3.Sync:
			c.be.Send(&pgproto3.ReadyForQuery{TxStatus: c.sess.TxStatus()})
			if err := c.be.Flush(); err != nil {
				return err
			}
		case *pgproto3.Flush:
			if err := c.be.Flush(); err != nil {
				return err
			}
		case *pgproto3.Close:
			if m.ObjectType == 'S' {
				delete(c.stmts, m.Name)
			} else {
				delete(c.portals, m.Name)
			}
			c.be.Send(&pgproto3.CloseComplete{})
		case *pgproto3.Terminate:
			return nil
		default:
			c.sendErr(&sql.Error{Severity: "ERROR", Code: "08P01", Msg: fmt.Sprintf("unsupported message %T", m)})
			c.be.Send(&pgproto3.ReadyForQuery{TxStatus: c.sess.TxStatus()})
			c.be.Flush()
		}
	}
}

func (c *conn) simpleQuery(q string) {
	if strings.TrimSpace(strings.Trim(q, "; \n\t")) == "" {
		c.be.Send(&pgproto3.EmptyQueryResponse{})
	} else {
		rs, err := c.sess.Exec(q)
		for _, r := range rs {
			c.sendNotices(r.Notices)
			if r.Cols != nil {
				c.sendRowDesc(r.Cols, nil)
				c.sendRows(r, nil)
			}
			if r.Tag == "" && r.Cols == nil {
				c.be.Send(&pgproto3.EmptyQueryResponse{})
			} else {
				c.be.Send(&pgproto3.CommandComplete{CommandTag: []byte(r.Tag)})
			}
		}
		if err != nil {
			c.sendErr(err)
		}
	}
	c.be.Send(&pgproto3.ReadyForQuery{TxStatus: c.sess.TxStatus()})
	c.be.Flush()
}

func (c *conn) sendNotices(ns []*sql.Error) {
	for _, n := range ns {
		c.be.Send(&pgproto3.NoticeResponse{Severity: n.Severity, SeverityUnlocalized: n.Severity, Code: n.Code, Message: n.Msg,
			Detail: n.Detail, Hint: n.Hint})
	}
}

func (c *conn) sendErr(e *sql.Error) {
	sev := e.Severity
	if sev == "" {
		sev = "ERROR"
	}
	c.be.Send(&pgproto3.ErrorResponse{Severity: sev, SeverityUnlocalized: sev, Code: e.Code, Message: e.Msg,
		Detail: e.Detail, Hint: e.Hint, Position: int32(e.Pos)})
}

func typLen(t uint32) int16 {
	switch t {
	case heap.BoolOID:
		return 1
	case heap.Int2OID:
		return 2
	case heap.Int4OID:
		return 4
	case heap.Int8OID:
		return 8
	}
	return -1
}

func format(formats []int16, i int) int16 {
	switch len(formats) {
	case 0:
		return 0
	case 1:
		return formats[0]
	}
	if i < len(formats) {
		return formats[i]
	}
	return 0
}

func (c *conn) sendRowDesc(cols []sql.Column, formats []int16) {
	if cols == nil {
		c.be.Send(&pgproto3.NoData{})
		return
	}
	fs := make([]pgproto3.FieldDescription, len(cols))
	for i, col := range cols {
		fs[i] = pgproto3.FieldDescription{Name: []byte(col.Name), TableOID: col.RelID, TableAttributeNumber: uint16(col.AttNo),
			DataTypeOID: col.Type, DataTypeSize: typLen(col.Type), TypeModifier: -1, Format: format(formats, i)}
	}
	c.be.Send(&pgproto3.RowDescription{Fields: fs})
}

func (c *conn) sendRows(r *sql.Result, formats []int16) {
	for _, row := range r.Rows {
		vals := make([][]byte, len(row))
		for i, v := range row {
			if v.Null {
				continue
			}
			if format(formats, i) == 1 {
				vals[i] = encodeBinary(v)
			} else {
				vals[i] = []byte(v.Text())
			}
		}
		c.be.Send(&pgproto3.DataRow{Values: vals})
	}
}

// encodeBinary is the type's send function.
func encodeBinary(v sql.Value) []byte {
	switch v.T {
	case heap.BoolOID:
		return []byte{byte(v.I)}
	case heap.Int2OID:
		return binary.BigEndian.AppendUint16(nil, uint16(v.I))
	case heap.Int4OID:
		return binary.BigEndian.AppendUint32(nil, uint32(v.I))
	case heap.Int8OID:
		return binary.BigEndian.AppendUint64(nil, uint64(v.I))
	case heap.NumericOID:
		return numericSend(v.S)
	}
	return []byte(v.S)
}

// numericSend encodes an integer-valued numeric in base-10000 digits (numeric_send).
func numericSend(s string) []byte {
	n, ok := new(big.Int).SetString(s, 10)
	if !ok {
		n = big.NewInt(0)
	}
	sign := uint16(0)
	if n.Sign() < 0 {
		sign = 0x4000
		n.Neg(n)
	}
	var digits []uint16
	base := big.NewInt(10000)
	for n.Sign() > 0 {
		m := new(big.Int)
		n.DivMod(n, base, m)
		digits = append([]uint16{uint16(m.Int64())}, digits...)
	}
	weight := int16(len(digits) - 1)
	for len(digits) > 0 && digits[len(digits)-1] == 0 {
		digits = digits[:len(digits)-1]
	}
	out := binary.BigEndian.AppendUint16(nil, uint16(len(digits)))
	out = binary.BigEndian.AppendUint16(out, uint16(weight))
	out = binary.BigEndian.AppendUint16(out, sign)
	out = binary.BigEndian.AppendUint16(out, 0)
	for _, d := range digits {
		out = binary.BigEndian.AppendUint16(out, d)
	}
	return out
}

// decodeParams converts Bind parameters using the statement's parameter types.
func decodeParams(types []uint32, formats []int16, raw [][]byte) ([]sql.Value, *sql.Error) {
	out := make([]sql.Value, len(raw))
	for i, b := range raw {
		t := uint32(0)
		if i < len(types) {
			t = types[i]
		}
		if b == nil {
			out[i] = sql.Value{T: heap.UnknownOID, Null: true}
			continue
		}
		if format(formats, i) == 1 {
			switch {
			case t == heap.Int2OID && len(b) == 2:
				out[i] = sql.Value{T: t, I: int64(int16(binary.BigEndian.Uint16(b)))}
			case t == heap.Int4OID && len(b) == 4:
				out[i] = sql.Value{T: t, I: int64(int32(binary.BigEndian.Uint32(b)))}
			case t == heap.Int8OID && len(b) == 8:
				out[i] = sql.Value{T: t, I: int64(binary.BigEndian.Uint64(b))}
			case t == heap.BoolOID && len(b) == 1:
				out[i] = sql.Value{T: t, I: int64(b[0])}
			case t == heap.TextOID || t == 0:
				out[i] = sql.Value{T: heap.TextOID, S: string(b)}
			default:
				return nil, &sql.Error{Severity: "ERROR", Code: "22P03", Msg: "incorrect binary data format in bind parameter " + strconv.Itoa(i+1)}
			}
			continue
		}
		out[i] = sql.Value{T: heap.UnknownOID, S: string(b)}
	}
	return out, nil
}
