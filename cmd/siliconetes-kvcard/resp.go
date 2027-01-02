package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
)

// RESP framing (https://valkey.io/topics/protocol/): requests are arrays of
// bulk strings or inline commands; replies use RESP2 or, after HELLO 3, RESP3.

const maxBulk = 512 << 20

var errProto = errors.New("Protocol error")

type reader struct{ r *bufio.Reader }

func (rd *reader) line() ([]byte, error) {
	l, err := rd.r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		return nil, fmt.Errorf("%w: too big inline request", errProto)
	}
	if err != nil {
		return nil, err
	}
	n := len(l) - 1
	if n > 0 && l[n-1] == '\r' {
		n--
	}
	return l[:n], nil
}

// command reads one request: a RESP array of bulk strings or an inline command.
func (rd *reader) command() ([][]byte, error) {
	for {
		l, err := rd.line()
		if err != nil {
			return nil, err
		}
		if len(l) == 0 {
			continue
		}
		if l[0] != '*' {
			return splitInline(l)
		}
		n, err := strconv.Atoi(string(l[1:]))
		if err != nil || n > 1024*1024 {
			return nil, fmt.Errorf("%w: invalid multibulk length", errProto)
		}
		if n <= 0 {
			continue
		}
		args := make([][]byte, n)
		for i := range args {
			h, err := rd.line()
			if err != nil {
				return nil, err
			}
			if len(h) == 0 || h[0] != '$' {
				return nil, fmt.Errorf("%w: expected '$', got '%s'", errProto, string(h[:min(len(h), 1)]))
			}
			m, err := strconv.Atoi(string(h[1:]))
			if err != nil || m < 0 || m > maxBulk {
				return nil, fmt.Errorf("%w: invalid bulk length", errProto)
			}
			b := make([]byte, m+2)
			if _, err := io.ReadFull(rd.r, b); err != nil {
				return nil, err
			}
			args[i] = b[:m]
		}
		return args, nil
	}
}

// splitInline splits an inline command on spaces, honouring double and single quotes.
func splitInline(l []byte) ([][]byte, error) {
	var args [][]byte
	i := 0
	for i < len(l) {
		for i < len(l) && (l[i] == ' ' || l[i] == '\t') {
			i++
		}
		if i >= len(l) {
			break
		}
		var a []byte
		if l[i] == '"' || l[i] == '\'' {
			q := l[i]
			i++
			for i < len(l) && l[i] != q {
				if q == '"' && l[i] == '\\' && i+1 < len(l) {
					i++
				}
				a = append(a, l[i])
				i++
			}
			if i >= len(l) {
				return nil, fmt.Errorf("%w: unbalanced quotes in request", errProto)
			}
			i++
		} else {
			for i < len(l) && l[i] != ' ' && l[i] != '\t' {
				a = append(a, l[i])
				i++
			}
		}
		args = append(args, a)
	}
	return args, nil
}

type writer struct {
	w     *bufio.Writer
	proto int // 2 or 3
}

func (w *writer) simple(s string) { w.w.WriteString("+" + s + "\r\n") }
func (w *writer) err(s string)    { w.w.WriteString("-" + s + "\r\n") }
func (w *writer) int(n int64)     { w.w.WriteString(":" + strconv.FormatInt(n, 10) + "\r\n") }
func (w *writer) bulk(b []byte) {
	w.w.WriteString("$" + strconv.Itoa(len(b)) + "\r\n")
	w.w.Write(b)
	w.w.WriteString("\r\n")
}
func (w *writer) bulkStr(s string) { w.bulk([]byte(s)) }
func (w *writer) null() {
	if w.proto == 3 {
		w.w.WriteString("_\r\n")
	} else {
		w.w.WriteString("$-1\r\n")
	}
}

// nullArray is the RESP2 null array (*-1), RESP3 null.
func (w *writer) nullArray() {
	if w.proto == 3 {
		w.w.WriteString("_\r\n")
	} else {
		w.w.WriteString("*-1\r\n")
	}
}
func (w *writer) array(n int) { w.w.WriteString("*" + strconv.Itoa(n) + "\r\n") }
func (w *writer) mapLen(n int) {
	if w.proto == 3 {
		w.w.WriteString("%" + strconv.Itoa(n) + "\r\n")
	} else {
		w.array(2 * n)
	}
}

// verbatim writes a RESP3 verbatim string (txt) or a RESP2 bulk string.
func (w *writer) verbatim(s string) {
	if w.proto == 3 {
		w.w.WriteString("=" + strconv.Itoa(len(s)+4) + "\r\ntxt:" + s + "\r\n")
		return
	}
	w.bulkStr(s)
}
