#!/usr/bin/env python3
"""Group the failed statements of a regression run by cause.

usage: classify.py RESULTS_DIR > failures.txt
Reads RESULTS_DIR/*.json written by split.py.
"""
import collections
import glob
import json
import os
import re
import sys

causes = collections.Counter()
features = collections.Counter()
examples = {}
for path in sorted(glob.glob(os.path.join(sys.argv[1], '*.json'))):
    test = os.path.basename(path)[:-5]
    for it in json.load(open(path))['items']:
        if it['ok']:
            continue
        got = ' '.join(it['got'])
        m = re.search(r'ERROR:  (.*?) is not supported by the siliconetes', got)
        if m:
            cause = 'feature not on the card'
            features[m.group(1)] += 1
        elif 'current transaction is aborted' in got:
            cause = 'cascade: transaction aborted by an earlier unsupported statement'
        elif re.search(r'relation "[^"]+" does not exist|table "[^"]+" does not exist', got) and \
                not re.search(r'does not exist', ' '.join(it['expected'])):
            cause = 'cascade: table not created by an earlier unsupported statement'
        elif 'syntax error' in got and 'syntax error' not in ' '.join(it['expected']):
            cause = 'syntax the card parser does not know'
        elif it['got'] and it['got'][0].startswith('ERROR') and it['expected'] and it['expected'][0].startswith('ERROR'):
            cause = 'both fail, error text differs'
        elif it['got'] and it['got'][0].startswith('ERROR'):
            cause = 'card fails, PostgreSQL succeeds'
        elif it['expected'] and it['expected'][0].startswith('ERROR'):
            cause = 'PostgreSQL fails, card succeeds'
        else:
            cause = 'different result rows (order without ORDER BY, state from earlier statements)'
        causes[cause] += 1
        examples.setdefault(cause, f'{test}.sql:{it["line"]}: {it["sql"][:100]!r}')
print('failed statements by cause')
for c, n in causes.most_common():
    print(f'{n:6d}  {c}\n        e.g. {examples[c]}')
print('\nfeatures reported as not supported (statements)')
for f, n in features.most_common():
    print(f'{n:6d}  {f}')

# statements rejected by the parser, by leading keyword and the token it stopped at
syn = collections.Counter()
syn_ex = {}
for path in sorted(glob.glob(os.path.join(sys.argv[1], '*.json'))):
    test = os.path.basename(path)[:-5]
    for it in json.load(open(path))['items']:
        got = ' '.join(it['got'])
        if it['ok'] or 'syntax error' not in got or 'syntax error' in ' '.join(it['expected']):
            continue
        m = re.search(r'syntax error at or near "([^"]*)"', got)
        words = it['sql'].split()
        k = f'{words[0].upper() if words else "(continuation)"} ... stopped at "{m.group(1) if m else "?"}"'
        syn[k] += 1
        syn_ex.setdefault(k, f'{test}.sql:{it["line"]}: {it["sql"][:90]!r}')
print('\nsyntax the card parser rejects (statements)')
for k, n in syn.most_common():
    print(f'{n:6d}  {k}\n        e.g. {syn_ex[k]}')
