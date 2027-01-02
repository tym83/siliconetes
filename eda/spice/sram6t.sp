* 6T SRAM bit cell of the object memory, sky130 1.8 V devices, tt corner, 27 C.
* Sequence: precharge, write 1, precharge, read, precharge, write 0, precharge, read, hold.
* Bitline load 50 fF (about 128 cells per column plus wire).
.include sky130_lib.spice
.param vdd=1.8 cbl=50f
.param wpd=0.84 wpg=0.42 wpu=0.42 l=0.15

.subckt bitcell bl blb wl q qb vdd vss
XPU1 q  qb vdd vdd sky130_fd_pr__pfet_01v8 w={wpu} l={l}
XPD1 q  qb vss vss sky130_fd_pr__nfet_01v8 w={wpd} l={l}
XPU2 qb q  vdd vdd sky130_fd_pr__pfet_01v8 w={wpu} l={l}
XPD2 qb q  vss vss sky130_fd_pr__nfet_01v8 w={wpd} l={l}
XPG1 bl  wl q  vss sky130_fd_pr__nfet_01v8 w={wpg} l={l}
XPG2 blb wl qb vss sky130_fd_pr__nfet_01v8 w={wpg} l={l}
.ends

Vdd vdd 0 {vdd}
Xc bl blb wl q qb vdd 0 bitcell
Cbl  bl  0 {cbl}
Cblb blb 0 {cbl}
* precharge (active low) and write drivers (pull one bitline to ground)
XPC1 bl  pchb vdd vdd sky130_fd_pr__pfet_01v8 w=2 l=0.15
XPC2 blb pchb vdd vdd sky130_fd_pr__pfet_01v8 w=2 l=0.15
XPE  bl  pchb blb vdd sky130_fd_pr__pfet_01v8 w=1 l=0.15
XWD1 blb w1 0 0 sky130_fd_pr__nfet_01v8 w=4 l=0.15
XWD0 bl  w0 0 0 sky130_fd_pr__nfet_01v8 w=4 l=0.15

* time in ns: write1 WL 2.5-4.5, read 7.5-9.5, write0 12.5-14.5, read 17.5-19.5, hold from 20
Vpch pchb 0 PWL(0 0 2n 0 2.05n {vdd} 5n {vdd} 5.05n 0 7n 0 7.05n {vdd} 10n {vdd} 10.05n 0
+ 12n 0 12.05n {vdd} 15n {vdd} 15.05n 0 17n 0 17.05n {vdd} 20n {vdd} 20.05n 0)
Vw1 w1 0 PWL(0 0 2.2n 0 2.25n {vdd} 4.6n {vdd} 4.65n 0)
Vw0 w0 0 PWL(0 0 12.2n 0 12.25n {vdd} 14.6n {vdd} 14.65n 0)
Vwl wl 0 PWL(0 0 2.5n 0 2.55n {vdd} 4.5n {vdd} 4.55n 0 7.5n 0 7.55n {vdd} 9.5n {vdd} 9.55n 0
+ 12.5n 0 12.55n {vdd} 14.5n {vdd} 14.55n 0 17.5n 0 17.55n {vdd} 19.5n {vdd} 19.55n 0)
.ic v(q)=0 v(qb)={vdd}

.tran 5p 30n uic
.control
run
meas tran t_write1 trig v(wl) val=0.9 rise=1 targ v(q) val=0.9 rise=1
meas tran t_read1  trig v(wl) val=0.9 rise=2 targ v(blb) val=1.7 fall=1 td=7.5n
meas tran t_write0 trig v(wl) val=0.9 rise=3 targ v(q) val=0.9 fall=1
meas tran t_read0  trig v(wl) val=0.9 rise=4 targ v(bl) val=1.7 fall=1 td=17.5n
meas tran q_after_read1 find v(q) at=9.4n
meas tran q_after_read0 find v(q) at=19.4n
meas tran q_hold_min min v(qb) from=21n to=30n
meas tran i_hold avg i(Vdd) from=25n to=30n
wrdata sram6t.dat v(wl) v(bl) v(blb) v(q) v(qb)
.endc
.end
