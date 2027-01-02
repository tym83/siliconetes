#!/bin/sh
# FPGA build of one block with the open toolchain (OSS CAD Suite: yosys, nextpnr, ecppack/icepack):
#   eda/fpga.sh <block> [ecp5|ice40]
# ecp5: LFE5U-85F CABGA381; ice40: iCE40UP5K SG48. The block sits in a serial-I/O wrapper
# (eda/fpga_wrap.py) so that its ports fit the package. Block-only LUT/FF/BRAM counts come from
# yosys stat of the block alone; fmax and device utilization come from nextpnr on the wrapped design.
set -e
ROOT=$(cd "$(dirname "$0")/.." && pwd)
. "$ROOT/eda/blocks.sh"
b=$1; FAM=${2:-ecp5}; block_info "$b"
b=$BN
OSS=${OSS:-/work/opt/oss-cad-suite}; export PATH=$OSS/bin:$PATH
W=/work/fpga/$b.$FAM; LOG=$ROOT/logs/eda/fpga; BIT=$ROOT/eda/bitstreams; mkdir -p "$W" "$LOG" "$BIT"
READ="read_verilog -sv -DSYNTHESIS $FILES; hierarchy -check -top $TOP"
# synth_ecp5/synth_ice40 have no -nofsm; marking every wire fsm_encoding=none has the same effect
NOFSM=""; [ -n "$SYNTH_OPTS" ] && NOFSM="setattr -set fsm_encoding \"none\" w:*;"
yosys -q -p "$READ; proc; write_json $W/ports.json" > /dev/null
python3 "$ROOT/eda/fpga_wrap.py" "$W/ports.json" "$TOP" > "$W/fpga_top.v" 2> "$LOG/$b.$FAM.wrap.txt"
case $FAM in
  ecp5)  SYN=synth_ecp5;  PNR="nextpnr-ecp5 --85k --package CABGA381 --lpf-allow-unconstrained --textcfg $W/top.config" ;;
  ice40) SYN=synth_ice40; PNR="nextpnr-ice40 --up5k --package sg48 --pcf-allow-unconstrained --asc $W/top.asc" ;;
esac
yosys -q -l "$LOG/$b.$FAM.block.log" -p "$READ; $NOFSM $SYN -top $TOP; tee -o $LOG/$b.$FAM.block.stat stat" > /dev/null
yosys -q -l "$LOG/$b.$FAM.synth.log" -p "$READ; read_verilog $W/fpga_top.v; $NOFSM $SYN -top fpga_top -json $W/top.json" > /dev/null
$PNR --json "$W/top.json" --freq 50 --seed 1 \
  --report "$LOG/$b.$FAM.report.json" > "$LOG/$b.$FAM.pnr.log" 2>&1 || true
case $FAM in
  ecp5)  [ -f "$W/top.config" ] && ecppack --compress "$W/top.config" "$BIT/$b.ecp5.bit" ;;
  ice40) [ -f "$W/top.asc" ] && icepack "$W/top.asc" "$BIT/$b.ice40.bin" ;;
esac
python3 - "$LOG/$b.$FAM.block.stat" "$LOG/$b.$FAM.report.json" "$b" "$FAM" <<'PY' | tee "$LOG/$b.$FAM.summary"
import json, re, sys, os
stat, rep, b, fam = sys.argv[1:]
cells = {}
for line in open(stat):
    m = re.match(r"\s+(\d+)\s+(?:[\d.E+]+\s+)?(\S+)$", line)
    if m: cells[m.group(2)] = int(m.group(1))
if fam == "ecp5":
    lut = cells.get("LUT4", 0) + 2 * cells.get("CCU2C", 0)
    ff = sum(v for k, v in cells.items() if k.startswith("TRELLIS_FF"))
    bram = cells.get("DP16KD", 0) + cells.get("PDPW16KD", 0); lram = cells.get("TRELLIS_DPR16X4", 0)
else:
    lut = cells.get("SB_LUT4", 0)
    ff = sum(v for k, v in cells.items() if k.startswith("SB_DFF"))
    bram = cells.get("SB_RAM40_4K", 0); lram = cells.get("SB_SPRAM256KA", 0)
out = f"{b} {fam} block_lut4={lut} block_ff={ff} block_bram={bram} block_lutram={lram}"
if os.path.exists(rep):
    r = json.load(open(rep))
    fmax = r.get("fmax", {})
    f = min((v["achieved"] for v in fmax.values()), default=None)
    u = r.get("utilization", {})
    key = "TRELLIS_COMB" if fam == "ecp5" else "ICESTORM_LC"
    comb = u.get(key, {})
    out += f" placed_{key.lower()}={comb.get('used')}/{comb.get('available')} fmax_MHz={f:.1f}" if f else " pnr=FAILED"
else:
    out += " pnr=FAILED"
print(out)
PY
