* 8-bit equality comparator for resourceVersion (optimistic concurrency check), sky130 tt 27 C.
* Per bit: static CMOS XNOR (8T) with input inverters; tree: 2x NAND4 + NOR2. output match loaded with 5 fF (node is not called eq: that is an ngspice operator).
* Stored value B = 0xA5; A sequence (one compare every 2.0 ns): A5 A4 A5 25 A5 5A A5 A5
.include sky130_lib.spice
.param l=0.15 wn=0.42 wp=0.84
.subckt inv a y vdd vss
XP y a vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XN y a vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
.ends
* y = a XNOR b = ab + a'b'
.subckt xnor2 a b y vdd vss
Xia a an vdd vss inv
Xib b bn vdd vss inv
XP1 y  an p1 vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XP2 p1 bn vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XP3 y  a  p2 vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XP4 p2 b  vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XN1 y  a  n1 vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
XN2 n1 bn vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
XN3 y  an n2 vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
XN4 n2 b  vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
.ends
.subckt nand4 a b c d y vdd vss
XP0 y a vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XP1 y b vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XP2 y c vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XP3 y d vdd vdd sky130_fd_pr__pfet_01v8 w={wp} l={l}
XN0 y a m1 vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}
XN1 m1 b m2 vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}
XN2 m2 c m3 vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}
XN3 m3 d vss vss sky130_fd_pr__nfet_01v8 w={4*wn} l={l}
.ends
.subckt nor2 a b y vdd vss
XP0 y a m1 vdd sky130_fd_pr__pfet_01v8 w={2*wp} l={l}
XP1 m1 b vdd vdd sky130_fd_pr__pfet_01v8 w={2*wp} l={l}
XN0 y a vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
XN1 y b vss vss sky130_fd_pr__nfet_01v8 w={wn} l={l}
.ends
Vdd vdd 0 1.8
Va0 ina0 0 PWL(0.000n 1.8 2.000n 1.8 2.050n 0 4.000n 0 4.050n 1.8 6.000n 1.8 6.050n 1.8 8.000n 1.8 8.050n 1.8 10.000n 1.8 10.050n 0 12.000n 0 12.050n 1.8 14.000n 1.8 14.050n 1.8)
Vb0 b0 0 1.8
Xx0 ina0 b0 xo0 vdd 0 xnor2
Va1 ina1 0 PWL(0.000n 0 2.000n 0 2.050n 0 4.000n 0 4.050n 0 6.000n 0 6.050n 0 8.000n 0 8.050n 0 10.000n 0 10.050n 1.8 12.000n 1.8 12.050n 0 14.000n 0 14.050n 0)
Vb1 b1 0 0
Xx1 ina1 b1 xo1 vdd 0 xnor2
Va2 ina2 0 PWL(0.000n 1.8 2.000n 1.8 2.050n 1.8 4.000n 1.8 4.050n 1.8 6.000n 1.8 6.050n 1.8 8.000n 1.8 8.050n 1.8 10.000n 1.8 10.050n 0 12.000n 0 12.050n 1.8 14.000n 1.8 14.050n 1.8)
Vb2 b2 0 1.8
Xx2 ina2 b2 xo2 vdd 0 xnor2
Va3 ina3 0 PWL(0.000n 0 2.000n 0 2.050n 0 4.000n 0 4.050n 0 6.000n 0 6.050n 0 8.000n 0 8.050n 0 10.000n 0 10.050n 1.8 12.000n 1.8 12.050n 0 14.000n 0 14.050n 0)
Vb3 b3 0 0
Xx3 ina3 b3 xo3 vdd 0 xnor2
Va4 ina4 0 PWL(0.000n 0 2.000n 0 2.050n 0 4.000n 0 4.050n 0 6.000n 0 6.050n 0 8.000n 0 8.050n 0 10.000n 0 10.050n 1.8 12.000n 1.8 12.050n 0 14.000n 0 14.050n 0)
Vb4 b4 0 0
Xx4 ina4 b4 xo4 vdd 0 xnor2
Va5 ina5 0 PWL(0.000n 1.8 2.000n 1.8 2.050n 1.8 4.000n 1.8 4.050n 1.8 6.000n 1.8 6.050n 1.8 8.000n 1.8 8.050n 1.8 10.000n 1.8 10.050n 0 12.000n 0 12.050n 1.8 14.000n 1.8 14.050n 1.8)
Vb5 b5 0 1.8
Xx5 ina5 b5 xo5 vdd 0 xnor2
Va6 ina6 0 PWL(0.000n 0 2.000n 0 2.050n 0 4.000n 0 4.050n 0 6.000n 0 6.050n 0 8.000n 0 8.050n 0 10.000n 0 10.050n 1.8 12.000n 1.8 12.050n 0 14.000n 0 14.050n 0)
Vb6 b6 0 0
Xx6 ina6 b6 xo6 vdd 0 xnor2
Va7 ina7 0 PWL(0.000n 1.8 2.000n 1.8 2.050n 1.8 4.000n 1.8 4.050n 1.8 6.000n 1.8 6.050n 0 8.000n 0 8.050n 1.8 10.000n 1.8 10.050n 0 12.000n 0 12.050n 1.8 14.000n 1.8 14.050n 1.8)
Vb7 b7 0 1.8
Xx7 ina7 b7 xo7 vdd 0 xnor2
Xn0 xo0 xo1 xo2 xo3 hn0 vdd 0 nand4
Xn1 xo4 xo5 xo6 xo7 hn1 vdd 0 nand4
Xnr hn0 hn1 match vdd 0 nor2
Cm match 0 5f
.tran 1p 16.0n
.control
run
meas tran t_eq_fall_1 when v(match)=0.9 fall=LAST from=2.025n to=4.000n
let d_eq_fall_1 = t_eq_fall_1 - 2.025e-9
print d_eq_fall_1
meas tran q_1 integ i(Vdd) from=2.000n to=4.000n
let e_1 = -q_1 * 1.8
print e_1
meas tran t_eq_rise_2 when v(match)=0.9 rise=LAST from=4.025n to=6.000n
let d_eq_rise_2 = t_eq_rise_2 - 4.025e-9
print d_eq_rise_2
meas tran q_2 integ i(Vdd) from=4.000n to=6.000n
let e_2 = -q_2 * 1.8
print e_2
meas tran t_eq_fall_3 when v(match)=0.9 fall=LAST from=6.025n to=8.000n
let d_eq_fall_3 = t_eq_fall_3 - 6.025e-9
print d_eq_fall_3
meas tran q_3 integ i(Vdd) from=6.000n to=8.000n
let e_3 = -q_3 * 1.8
print e_3
meas tran t_eq_rise_4 when v(match)=0.9 rise=LAST from=8.025n to=10.000n
let d_eq_rise_4 = t_eq_rise_4 - 8.025e-9
print d_eq_rise_4
meas tran q_4 integ i(Vdd) from=8.000n to=10.000n
let e_4 = -q_4 * 1.8
print e_4
meas tran t_eq_fall_5 when v(match)=0.9 fall=LAST from=10.025n to=12.000n
let d_eq_fall_5 = t_eq_fall_5 - 10.025e-9
print d_eq_fall_5
meas tran q_5 integ i(Vdd) from=10.000n to=12.000n
let e_5 = -q_5 * 1.8
print e_5
meas tran t_eq_rise_6 when v(match)=0.9 rise=LAST from=12.025n to=14.000n
let d_eq_rise_6 = t_eq_rise_6 - 12.025e-9
print d_eq_rise_6
meas tran q_6 integ i(Vdd) from=12.000n to=14.000n
let e_6 = -q_6 * 1.8
print e_6
meas tran q_7 integ i(Vdd) from=14.000n to=16.000n
let e_7 = -q_7 * 1.8
print e_7
wrdata xnor_eq8.dat v(ina0) v(ina7) v(xo0) v(hn0) v(match)
.endc
.end
