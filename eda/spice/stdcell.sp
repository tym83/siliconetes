* The most used cell of the ose_top sky130 netlist, sky130_fd_sc_hd__nand2_1 (3193 instances),
* and its flip-flop sky130_fd_sc_hd__dfxtp_1 (2526 instances, the largest share of area), simulated from the cells' own
* transistor netlists (libs.ref/sky130_fd_sc_hd/spice). Load: four nand2_1 inputs (fan-out of 4).
.include sky130_lib.spice
.include sky130_fd_sc_hd.spice
Vdd vpwr 0 1.8
* input shaping: an ideal edge through one nand2_1 gives a realistic slew at the cell under test
Vin in 0 PULSE(1.8 0 1n 20p 20p 2n 4n)
Xdrv in vpwr 0 0 vpwr vpwr a sky130_fd_sc_hd__nand2_1
Xdut a vpwr 0 0 vpwr vpwr y sky130_fd_sc_hd__nand2_1
Xl1 y vpwr 0 0 vpwr vpwr l1 sky130_fd_sc_hd__nand2_1
Xl2 y vpwr 0 0 vpwr vpwr l2 sky130_fd_sc_hd__nand2_1
Xl3 y vpwr 0 0 vpwr vpwr l3 sky130_fd_sc_hd__nand2_1
Xl4 y vpwr 0 0 vpwr vpwr l4 sky130_fd_sc_hd__nand2_1
* flip-flop: 250 MHz clock, D toggles mid-cycle
Vclk clk 0 PULSE(0 1.8 0.5n 50p 50p 1.95n 4n)
Vd d 0 PULSE(0 1.8 1.5n 50p 50p 3.95n 8n)
Xff clk d 0 0 vpwr vpwr q sky130_fd_sc_hd__dfxtp_1
Xq1 q vpwr 0 0 vpwr vpwr m1 sky130_fd_sc_hd__nand2_1
Xq2 q vpwr 0 0 vpwr vpwr m2 sky130_fd_sc_hd__nand2_1
Xq3 q vpwr 0 0 vpwr vpwr m3 sky130_fd_sc_hd__nand2_1
Xq4 q vpwr 0 0 vpwr vpwr m4 sky130_fd_sc_hd__nand2_1
.tran 1p 20n
.control
run
meas tran nand2_tphl trig v(a) val=0.9 rise=2 targ v(y) val=0.9 fall=2
meas tran nand2_tplh trig v(a) val=0.9 fall=2 targ v(y) val=0.9 rise=2
meas tran nand2_slew_in trig v(a) val=0.36 rise=2 targ v(a) val=1.44 rise=2
meas tran dff_clk_q_rise trig v(clk) val=0.9 rise=2 targ v(q) val=0.9 rise=1
meas tran dff_clk_q_fall trig v(clk) val=0.9 rise=3 targ v(q) val=0.9 fall=1
wrdata stdcell.dat v(a) v(y) v(clk) v(d) v(q)
.endc
.end
