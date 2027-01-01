#!/usr/bin/env python3
"""Reference model of yaml_lexer (the Kubernetes-manifest subset of YAML).

lex(data) returns the token list [(type, style, offset, length), ...] that the
RTL must produce for one input stream. The model steps one character per
iteration and, like the RTL, may keep a character for a second step when a
single character closes one token and starts another.
"""

INDENT, DEDENT, NEWLINE, DOC_START, SEQ_ITEM, SCALAR, KEY = 1, 2, 3, 4, 5, 6, 7
LBRACE, RBRACE, LBRACK, RBRACK, COMMA, COMMENT, UNSUPPORTED, EOF = 8, 9, 10, 11, 12, 13, 14, 15
PLAIN, SINGLE, DOUBLE = 0, 1, 2
NAMES = {1: "INDENT", 2: "DEDENT", 3: "NEWLINE", 4: "DOC_START", 5: "SEQ_ITEM", 6: "SCALAR",
         7: "KEY", 8: "LBRACE", 9: "RBRACE", 10: "LBRACK", 11: "RBRACK", 12: "COMMA",
         13: "COMMENT", 14: "UNSUPPORTED", 15: "EOF"}

DEPTH = 16          # indentation stack entries (RTL parameter DEPTH)
MAXCOL = 255        # columns are 8-bit; column 255 and beyond cannot be pushed
UNSUP_CHARS = set(b"&*!|>%@`?")
SPACE = set(b" \t\r")


def lex(data):
    toks = []
    stack = []
    state = "LINE"
    off = col = 0
    flow = 0
    has_content = False
    dedenting = False
    start = lastns = colon_off = qend = dcol = 0
    prev_space = False
    pend = None
    i = 0
    n = len(data)
    eof = False

    def emit(t, style=0, o=0, ln=0):
        toks.append((t, style, o, ln & 0xFFFF))

    while True:
        if i < n:
            c = data[i]
        elif i == n:
            c = 0x0A            # virtual newline after the last byte
        else:
            c = None            # end of input reached
            eof = True
        consume = True

        if state == "EOF":
            if stack:
                stack.pop()
                emit(DEDENT, 0, off, 0)
                continue
            emit(EOF, 0, off, 0)
            return toks

        if eof:
            if state == "LINE":
                state = "EOF"
                continue
            emit(UNSUPPORTED, 0, off, 0)
            state = "EOF"
            continue

        top = stack[-1] if stack else 0
        if state == "LINE":
            if c == 0x20 or c == 0x0D or c == 0x0A:
                pass
            elif c == 0x09:
                emit(UNSUPPORTED, 0, off, 1)
            elif c == 0x23:
                state, start = "COMMENT", off
            elif col > top:
                if dedenting or len(stack) == DEPTH or col >= MAXCOL:
                    emit(UNSUPPORTED, 0, off, 0)
                else:
                    stack.append(col)
                    emit(INDENT, 0, off, col)
                state, dedenting, consume = "TOK", False, False
            elif col == top:
                state, dedenting, consume = "TOK", False, False
            else:
                stack.pop()
                emit(DEDENT, 0, off, 0)
                dedenting, consume = True, False
        elif state == "TOK":
            if c in SPACE:
                pass
            elif c == 0x0A:
                if flow == 0:
                    if has_content:
                        emit(NEWLINE, 0, off, 0)
                    has_content = False
                    state = "LINE"
            elif c == 0x23:
                state, start = "COMMENT", off
            elif c == 0x22:
                state, start = "DQ", off + 1
            elif c == 0x27:
                state, start = "SQ", off + 1
            elif c == 0x7B:
                emit(LBRACE, 0, off, 1); flow = min(flow + 1, 255); has_content = True
            elif c == 0x5B:
                emit(LBRACK, 0, off, 1); flow = min(flow + 1, 255); has_content = True
            elif c == 0x7D:
                emit(RBRACE, 0, off, 1); flow = max(flow - 1, 0); has_content = True
            elif c == 0x5D:
                emit(RBRACK, 0, off, 1); flow = max(flow - 1, 0); has_content = True
            elif c == 0x2C and flow:
                emit(COMMA, 0, off, 1); has_content = True
            elif c == 0x2D and not flow:
                state, start, dcol = "DASH1", off, col
            elif c in UNSUP_CHARS:
                emit(UNSUPPORTED, 0, off, 1); has_content = True
            else:
                state, start, lastns, prev_space = "PLAIN", off, off, False
        elif state == "PLAIN":
            if c == 0x0A or (c == 0x23 and prev_space) or (flow and c in b",]}"):
                emit(SCALAR, PLAIN, start, lastns - start + 1); has_content = True
                state, consume = "TOK", False
            elif c in SPACE:
                prev_space = True
            elif c == 0x3A:
                state, colon_off = "PCOLON", off
            else:
                lastns, prev_space = off, False
        elif state == "PCOLON":
            if c in SPACE or c == 0x0A or (flow and c in b",]}"):
                emit(KEY, PLAIN, start, lastns - start + 1); has_content = True
                state, consume = "TOK", False
            else:
                lastns, prev_space, state, consume = colon_off, False, "PLAIN", False
        elif state == "DQ":
            if c == 0x5C:
                state = "DQE"
            elif c == 0x22:
                pend, state = (DOUBLE, start, off - start), "AFTERQ"
        elif state == "DQE":
            state = "DQ"
        elif state == "SQ":
            if c == 0x27:
                state, qend = "SQQ", off
        elif state == "SQQ":
            if c == 0x27:
                state = "SQ"
            else:
                pend, state, consume = (SINGLE, start, qend - start), "AFTERQ", False
        elif state == "AFTERQ":
            if c in SPACE:
                pass
            elif c == 0x3A:
                emit(KEY, pend[0], pend[1], pend[2]); has_content = True
                state = "TOK"
            else:
                emit(SCALAR, pend[0], pend[1], pend[2]); has_content = True
                state, consume = "TOK", False
        elif state == "COMMENT":
            if c == 0x0A:
                emit(COMMENT, 0, start, off - start)
                state, consume = "TOK", False
        elif state == "DASH1":
            if c == 0x20 or c == 0x09:
                emit(SEQ_ITEM, 0, start, 1); has_content = True
                state = "SEQCOL"
            elif c == 0x0A or c == 0x0D:
                emit(SEQ_ITEM, 0, start, 1); has_content = True
                state, consume = "TOK", False
            elif c == 0x2D and dcol == 0:
                state = "DASH2"
            else:
                state, lastns, prev_space, consume = "PLAIN", start, False, False
        elif state == "SEQCOL":
            if c == 0x20 or c == 0x09:
                pass
            elif c in b"\n\r#":
                state, consume = "TOK", False
            else:
                if len(stack) == DEPTH or col >= MAXCOL:
                    emit(UNSUPPORTED, 0, off, 0)
                else:
                    stack.append(col)
                    emit(INDENT, 0, off, col)
                state, consume = "TOK", False
        elif state == "DASH2":
            if c == 0x2D:
                state = "DASH3"
            else:
                state, lastns, prev_space, consume = "PLAIN", start + 1, False, False
        elif state == "DASH3":
            if c in b" \t\n\r":
                emit(DOC_START, 0, start, 3)
                state, consume = "TOK", False
            else:
                state, lastns, prev_space, consume = "PLAIN", start + 2, False, False

        if consume:
            if i < n:
                col = 0 if c == 0x0A else min(col + 1, MAXCOL)
                off += 1
            i += 1


def show(data, toks):
    for t, s, o, ln in toks:
        text = data[o:o + ln].decode(errors="replace") if t in (SCALAR, KEY, COMMENT) else ""
        print("%-11s style=%d off=%4d len=%3d %r" % (NAMES[t], s, o, ln, text))


if __name__ == "__main__":
    import sys
    d = open(sys.argv[1], "rb").read()
    show(d, lex(d))
