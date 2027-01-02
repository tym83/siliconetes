#!/bin/sh
# Gate-level synthesis of one block: eda/synth.sh <block> [clock_period_ns]
#  1. Yosys generic `synth` -> netlist of Yosys internal cells (for gate-level simulation with simcells.v);
#     splitnets gives every bit its own wire, so that Verilator sees no false loops through carry vectors
#  2. Yosys `synth` + `dfflibmap`/`abc -liberty` on sky130_fd_sc_hd (tt, 25 C, 1.80 V) -> cell count and area
#  3. OpenROAD quick estimate: floorplan at 40 % utilization, global placement, wire RC from placement,
#     repair_design (buffers for fanout, slew, capacitance), then OpenSTA -> worst path and fmax with an
#     ideal clock. The layout flow (eda/layout.sh) gives the post-route number.
# Outputs: eda/netlists/<block>.{generic,sky130}.v, logs/eda/synth/<block>.*.log
set -e
ROOT=$(cd "$(dirname "$0")/.." && pwd)
. "$ROOT/eda/blocks.sh"
b=$1; PERIOD=${2:-10}
block_info "$b"
b=$BN
PDK_ROOT=${PDK_ROOT:-/work/pdk}
SC=$PDK_ROOT/sky130A/libs.ref/sky130_fd_sc_hd
LIB=$SC/lib/sky130_fd_sc_hd__tt_025C_1v80.lib
# cells LibreLane also keeps out of synthesis on sky130_fd_sc_hd
DONT="-dont_use *lpflow* -dont_use *probe* -dont_use *dlygate* -dont_use *clkbuf_16* -dont_use *_0"
OUT=$ROOT/eda/netlists; LOG=$ROOT/logs/eda/synth
mkdir -p "$OUT" "$LOG"
# Yosys' own SystemVerilog frontend is the reference; if it rejects the RTL, the error is kept in
# <block>.parse.log and the block goes through sv2v (Verilog-2005) so that the rest of the flow still runs.
if ! yosys -q -p "read_verilog -sv -DSYNTHESIS $FILES" > "$LOG/$b.parse.log" 2>&1; then
  echo "$b: yosys read_verilog failed ($(grep -m1 ERROR "$LOG/$b.parse.log")); using sv2v $(sv2v --version)" | tee -a "$LOG/$b.parse.log"
  sv2v -DSYNTHESIS $FILES > "$OUT/$b.sv2v.v"
  FILES=$OUT/$b.sv2v.v
fi
READ="read_verilog -sv -DSYNTHESIS $FILES; $CHPARAM; hierarchy -check -top $TOP"

yosys -q -l "$LOG/$b.generic.log" -p "$READ; synth -top $TOP -flatten $SYNTH_OPTS; splitnets; opt_clean -purge; \
  tee -o $LOG/$b.generic.stat stat; write_verilog -noattr $OUT/$b.generic.v"

yosys -q -l "$LOG/$b.sky130.log" -p "$READ; synth -top $TOP -flatten $SYNTH_OPTS; \
  dfflibmap $DONT -liberty $LIB; abc $DONT -D $(awk "BEGIN{print $PERIOD*1000}") -liberty $LIB; \
  hilomap -hicell sky130_fd_sc_hd__conb_1 HI -locell sky130_fd_sc_hd__conb_1 LO; \
  setundef -zero; splitnets -ports; opt_clean -purge; \
  tee -o $LOG/$b.sky130.stat stat -liberty $LIB; write_verilog -noattr -noexpr $OUT/$b.sky130.v"

cat > "$LOG/$b.sta.tcl" <<TCL
read_lef $SC/techlef/sky130_fd_sc_hd__nom.tlef
read_lef $SC/lef/sky130_fd_sc_hd.lef
read_liberty $LIB
read_verilog $OUT/$b.sky130.v
link_design $TOP
create_clock -name clk -period $PERIOD [get_ports clk]
set_input_delay 0 -clock clk [delete_from_list [all_inputs] [get_ports clk]]
set_output_delay 0 -clock clk [all_outputs]
set_load 0.01 [all_outputs]
set_driving_cell -lib_cell sky130_fd_sc_hd__buf_2 [delete_from_list [all_inputs] [get_ports clk]]
puts "netlist only, no buffering:"; report_clock_min_period
set_dont_use {*lpflow* *probe* *dlygate* *clkbuf_16*}
set_thread_count 4
initialize_floorplan -utilization 40 -aspect_ratio 1 -core_space 10 -site unithd
make_tracks
place_pins -hor_layers met3 -ver_layers met2
global_placement -density 0.6
set_wire_rc -signal -layer met2
set_wire_rc -clock -layer met5
estimate_parasitics -placement
set_max_fanout 10 [current_design]
repair_design
estimate_parasitics -placement
puts "after placement and repair_design:"
report_checks -path_delay max -format full_clock_expanded -digits 3
report_wns -digits 3
report_worst_slack -max -digits 3
report_clock_min_period
TCL
openroad -no_init -exit "$LOG/$b.sta.tcl" > "$LOG/$b.sta.log" 2>&1

cells=$(awk '$NF=="cells"{print $1; exit}' "$LOG/$b.sky130.stat")
ffs=$(awk '$NF ~ /sky130_fd_sc_hd__(e?df|dl|sdf)/{n+=$1} END{print n+0}' "$LOG/$b.sky130.stat")
area=$(awk '/Chip area/{a=$NF} END{print a}' "$LOG/$b.sky130.stat")
gcells=$(awk '$NF=="cells"{print $1; exit}' "$LOG/$b.generic.stat")
# the critical delay is the longer of the register-to-register minimum period and the worst path
# including the block's inputs and outputs (driven and captured by registers outside the block)
pmin=$(grep -oE 'period_min = [0-9.]+' "$LOG/$b.sta.log" | tail -1 | awk '{print $3}')
ws=$(awk '/^worst slack/{print $NF}' "$LOG/$b.sta.log")
fmax=$(awk -v p="$pmin" -v w="$ws" -v T="$PERIOD" 'BEGIN{d=T-w; if (p>d) d=p; printf "%.1f", 1000/d}')
echo "$b top=$TOP generic_cells=$gcells sky130_cells=$cells flops=$ffs area_um2=$area worst_slack_ns=$ws reg2reg_period_ns=$pmin fmax_MHz=$fmax" | tee "$LOG/$b.summary"
