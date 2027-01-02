read_lef /work/pdk/sky130A/libs.ref/sky130_fd_sc_hd/techlef/sky130_fd_sc_hd__nom.tlef
read_lef /work/pdk/sky130A/libs.ref/sky130_fd_sc_hd/lef/sky130_fd_sc_hd.lef
read_liberty /work/pdk/sky130A/libs.ref/sky130_fd_sc_hd/lib/sky130_fd_sc_hd__tt_025C_1v80.lib
read_verilog /work/ks/eda/netlists/pgcard_scan_filter.sky130.v
link_design scan_filter
create_clock -name clk -period 10 [get_ports clk]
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
