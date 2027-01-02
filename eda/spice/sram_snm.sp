* Static noise margin of the 6T cell (butterfly curve): half cell = inverter plus access transistor,
* bitline held at VDD. Read SNM: WL=VDD; hold SNM: WL=0. Same device sizes as sram6t.sp.
.include sky130_lib.spice
.param vdd=1.8 wpd=0.84 wpg=0.42 wpu=0.42 l=0.15
Vdd vdd 0 {vdd}
Vin in 0 0
Vwlr wlr 0 {vdd}
Vwlh wlh 0 0
* read-mode half cell
XPUr outr in vdd vdd sky130_fd_pr__pfet_01v8 w={wpu} l={l}
XPDr outr in 0   0   sky130_fd_pr__nfet_01v8 w={wpd} l={l}
XPGr vdd  wlr outr 0 sky130_fd_pr__nfet_01v8 w={wpg} l={l}
* hold-mode half cell
XPUh outh in vdd vdd sky130_fd_pr__pfet_01v8 w={wpu} l={l}
XPDh outh in 0   0   sky130_fd_pr__nfet_01v8 w={wpd} l={l}
XPGh vdd  wlh outh 0 sky130_fd_pr__nfet_01v8 w={wpg} l={l}
.dc Vin 0 {vdd} 0.002
.control
run
wrdata sram_snm.dat v(outr) v(outh)
.endc
.end
