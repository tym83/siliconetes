#!/bin/sh
# usage: lpfcheck.sh <board> <nextpnr device flag>
B=$1; D=$2
export PATH=/work/tools/oss-cad-suite/bin:$PATH
mkdir -p /work/hw/$B/iotest && cd /work/hw/$B/iotest
python3 /work/gen/iotest.py ../$B.lpf iotest
yosys -q -p "synth_ecp5 -top top -json iotest.json" iotest.v
nextpnr-ecp5 $D --package CABGA381 --lpf iotest.lpf --json iotest.json --textcfg iotest.config --freq 25 -q -l nextpnr.log
echo "nextpnr exit $?"
ecppack iotest.config iotest.bit && ls -la iotest.bit
grep -E "IOs|Device utilisation|TRELLIS_IO|Max frequency" nextpnr.log | head -6
