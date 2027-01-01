# yaml_lexer

Streaming lexer for the subset of YAML that Kubernetes manifests use, with JSON as a subset. It turns the
bytes of a manifest (from a `kubectl apply` body or a file fetched from a git repository) into a stream of
tokens with byte offsets, so that the firmware parser works on tokens instead of characters. Anything
outside the subset produces an `UNSUPPORTED` token, and firmware then parses that document in software.

Supported: block mappings and sequences by indentation (INDENT/DEDENT as in Python), `key:`, `- ` items,
plain, single-quoted and double-quoted scalars (with `''` and `\"` escapes), `#` comments, `---` document
separators, flow `{}` `[]` `,` (JSON objects and arrays, also spread over several lines), CRLF line ends.
Unsupported (token `UNSUPPORTED`): anchors `&`, aliases `*`, tags `!`, block scalars `|` `>`, directives `%`,
reserved `@` `` ` ``, complex keys `?`, tabs in indentation, an unterminated quote or flow collection at the
end of the stream, a dedent to a column that matches no open level, nesting deeper than `DEPTH`.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `in_valid` / `in_ready` | in / out | 1 | byte handshake; `in_ready` depends combinationally on `in_data` and the state |
| `in_data` | in | 8 | byte |
| `in_last` | in | 1 | marks the last byte of a stream |
| `out_valid` / `out_ready` | out / in | 1 | token handshake |
| `out_type` | out | 4 | token type (table below) |
| `out_style` | out | 2 | 0 plain, 1 single-quoted, 2 double-quoted (SCALAR and KEY) |
| `out_off` | out | `OFFW`=24 | byte offset of the token in the stream (content start for quoted scalars) |
| `out_len` | out | `LENW`=16 | length in bytes (quotes excluded; new column for INDENT) |

Parameters: `OFFW` (24), `LENW` (16), `DEPTH` (16 indentation levels).

| Code | Token | Code | Token |
|---|---|---|---|
| 1 | INDENT | 8 | LBRACE `{` |
| 2 | DEDENT | 9 | RBRACE `}` |
| 3 | NEWLINE (end of a line with content) | A | LBRACK `[` |
| 4 | DOC_START `---` | B | RBRACK `]` |
| 5 | SEQ_ITEM `-` | C | COMMA (inside flow only) |
| 6 | SCALAR | D | COMMENT (offset of `#`, length to end of line) |
| 7 | KEY (scalar followed by `:`) | E | UNSUPPORTED |
|   |   | F | EOF |

A `- ` item opens an indentation level at the column of its content, so `- name: a` followed by
`  image: b` gives `SEQ_ITEM INDENT KEY SCALAR NEWLINE KEY SCALAR` and the next `-` at the outer column
closes that level with a DEDENT. Inside flow collections newlines and indentation are ignored.

## State machine

One state step per clock. A byte is consumed in the step that finishes with it; if a byte both ends one
token and starts the next (a newline after a plain scalar, `,` after a JSON value), the byte is held and
processed again in the next clock. At most one token is emitted per clock.

| State | Role |
|---|---|
| `S_LINE` | counts indentation at the start of a line; compares the column with the stack top and emits INDENT or DEDENT (one per clock) |
| `S_TOK` | between tokens: skips spaces, emits punctuation and NEWLINE, dispatches to the scalar states |
| `S_PLAIN` / `S_PCOLON` | plain scalar; tracks the last non-space byte; `:` followed by a space, a newline or a flow terminator makes it a KEY |
| `S_DQ` / `S_DQE` | double-quoted scalar and its backslash escape |
| `S_SQ` / `S_SQQ` | single-quoted scalar and the `''` escape |
| `S_AFTERQ` | after a closing quote: `:` makes the pending scalar a KEY, anything else a SCALAR |
| `S_COMMENT` | comment to the end of the line |
| `S_DASH1` `S_DASH2` `S_DASH3` | `-` at a token start: sequence item, `---` document start at column 0, or a plain scalar such as `-5` |
| `S_SEQCOL` | spaces after `- `; pushes the content column as a new indentation level |
| `S_EOF` | after `in_last` and one virtual newline: DEDENT for every open level, then EOF; the lexer then restarts for the next stream |

## Measured

The testbench (`sim/yaml/tb_yaml_lexer.sv`) streams four manifests and 401 generated streams twice, first
with the token sink always ready and then with pseudo-random stalls on both sides, and compares every
token with the Python reference model `sim/yaml/yaml_ref.py` (vectors from `sim/yaml/gen_vectors.py`).
Cycles are counted from the previous stream's EOF token to this stream's EOF token, sink always ready
(`logs/rtl-a/yaml.sim.log`):

| Stream | Bytes | Tokens | Clocks | Clocks per byte |
|---|---|---|---|---|
| `manifests/deployment.yaml` (Deployment) | 1288 | 198 | 1464 | 1.136 |
| `manifests/configmap.yaml` (two ConfigMaps, `---`) | 383 | 78 | 458 | 1.195 |
| `manifests/object.json` (Service as JSON) | 358 | 56 | 374 | 1.044 |
| `manifests/unsupported.yaml` (anchor, alias, block scalar, tag) | 92 | 30 | 116 | 1.260 |

All 3832 tokens of both passes match (0 errors). Verilator `-Wall` lint clean (`logs/rtl-a/yaml.lint.log`).
Yosys 0.33 generic synthesis: 2958 cells, 320 flip-flops (`logs/rtl-a/yaml.yosys.log`).

Run: `sim/yaml/run.sh`; regenerate vectors with `python3 sim/yaml/gen_vectors.py`;
print the tokens of any file with `python3 sim/yaml/yaml_ref.py <file>`.
