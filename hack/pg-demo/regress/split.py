#!/usr/bin/env python3
"""Per-statement comparison of psql -a output with PostgreSQL's expected/*.out.

psql -a echoes every input line as it reads it, and a statement's output
appears right after the line that completes it. Both the expected file and
our result file are cut at the echoes of the input lines, so every statement
gets the output block that follows it. A statement passes when its block is
identical in both files.

usage: split.py SQL EXPECTED RESULT [--json]
"""
import json
import re
import sys


def statements(lines):
    """Indices of input lines that complete a statement or a psql meta-command."""
    ends = []
    in_str = in_dq = False
    dollar = None
    depth = 0          # /* */ nesting
    parens = 0
    pending = False    # non-blank SQL text since the last terminator
    for i, line in enumerate(lines):
        j = 0
        stripped = line.strip()
        if not pending and depth == 0 and not in_str and stripped.startswith('\\'):
            ends.append(i)
            continue
        while j < len(line):
            c = line[j]
            two = line[j:j + 2]
            if depth:
                if two == '*/':
                    depth -= 1
                    j += 2
                    continue
                if two == '/*':
                    depth += 1
                    j += 2
                    continue
                j += 1
                continue
            if dollar:
                if line.startswith(dollar, j):
                    j += len(dollar)
                    dollar = None
                    continue
                j += 1
                continue
            if in_str:
                if c == "'":
                    in_str = False
                j += 1
                continue
            if in_dq:
                if c == '"':
                    in_dq = False
                j += 1
                continue
            if two == '--':
                break
            if two == '/*':
                depth += 1
                j += 2
                continue
            if c == "'":
                in_str = True
                pending = True
            elif c == '"':
                in_dq = True
                pending = True
            elif c == '$':
                m = re.match(r'\$[A-Za-z_]*\$', line[j:])
                if m:
                    dollar = m.group(0)
                    j += len(dollar)
                    pending = True
                    continue
                pending = True
            elif c == '(':
                parens += 1
                pending = True
            elif c == ')':
                parens -= 1
            elif c == ';' and parens <= 0:
                ends.append(i)
                pending = False
                parens = 0
            elif c == '\\' and not pending:
                ends.append(i)
                break
            elif not c.isspace():
                pending = True
            j += 1
    return ends


def blocks(sql_lines, out_lines):
    """Map statement end line -> output block, following the echoed input."""
    ends = set(statements(sql_lines))
    res = {}
    j = 0
    last_end = None
    for i, line in enumerate(sql_lines):
        if line.strip() == '':
            continue
        k = j
        while k < len(out_lines) and out_lines[k] != line:
            k += 1
        if k == len(out_lines):
            return res, i          # echo lost: the rest is unmatched
        if last_end is not None:
            res.setdefault(last_end, []).extend(out_lines[j:k])
        j = k + 1
        last_end = i if i in ends else None
        if i in ends:
            res.setdefault(i, [])
    if last_end is not None:
        res.setdefault(last_end, []).extend(out_lines[j:])
    return res, None


def norm(block):
    # blank lines between statements belong to the input echo, not the output
    b = list(block)
    while b and b[-1].strip() == '':
        b.pop()
    while b and b[0].strip() == '':
        b.pop(0)
    return b


def main():
    sql = open(sys.argv[1]).read().split('\n')
    exp = open(sys.argv[2]).read().split('\n')
    got = open(sys.argv[3]).read().split('\n')
    eb, _ = blocks(sql, exp)
    gb, lost = blocks(sql, got)
    ends = statements(sql)
    starts = {}
    prev = -1
    for e in ends:
        starts[e] = prev + 1
        prev = e
    passed, failed, unsupported, items = 0, 0, 0, []
    for e in ends:
        text = '\n'.join(l for l in sql[starts[e]:e + 1] if l.strip() and not l.strip().startswith('--'))
        want = norm(eb.get(e, []))
        have = norm(gb.get(e, [])) if (lost is None or e < lost) else ['<no output: result file ended>']
        ok = want == have
        unsup = any('not supported by the siliconetes' in l for l in have)
        if ok:
            passed += 1
        else:
            failed += 1
            unsupported += unsup
        items.append({'line': e + 1, 'sql': text, 'ok': ok, 'unsupported': unsup,
                      'expected': want, 'got': have})
    summary = {'statements': len(ends), 'passed': passed, 'failed': failed,
               'failed_unsupported_feature': unsupported}
    if '--json' in sys.argv:
        print(json.dumps({'summary': summary, 'items': items}, indent=1))
    else:
        print(json.dumps(summary))


if __name__ == '__main__':
    main()
