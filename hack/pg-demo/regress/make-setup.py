#!/usr/bin/env python3
"""Extract the parts of src/test/regress/sql/test_setup.sql (REL_19_0) that the
card's subset needs: the \\getenv line and the blocks that create and fill
INT2_TBL, INT4_TBL, INT8_TBL, TEXT_TBL, onek, onek2, tenk1 and tenk2.
Statements are copied verbatim; a block runs from its CREATE TABLE to the
next blank line after it.

usage: make-setup.py TEST_SETUP_SQL > setup.sql
"""
import re
import sys

WANT = ['int2_tbl', 'int4_tbl', 'int8_tbl', 'text_tbl', 'onek', 'onek2', 'tenk1', 'tenk2']
lines = open(sys.argv[1]).read().split('\n')
out = ['-- extracted from src/test/regress/sql/test_setup.sql at REL_19_0 by make-setup.py']
out += [l for l in lines if l.startswith('\\getenv abs_srcdir')]
i = 0
while i < len(lines):
    m = re.match(r'CREATE TABLE (\w+)', lines[i])
    if m and m.group(1).lower() in WANT:
        j = i
        while j < len(lines):
            out.append(lines[j])
            if lines[j].startswith('VACUUM') or lines[j].startswith('COPY'):
                if lines[j].startswith('VACUUM'):
                    break
            j += 1
        out.append('')
        i = j
    i += 1
print('\n'.join(out))
