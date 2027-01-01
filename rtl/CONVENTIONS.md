# RTL conventions

These rules keep one source of truth from RTL through gates to layout.

- Language: the SystemVerilog subset that Yosys 0.33+ `read_verilog -sv` accepts and Verilator 5 lints
  cleanly with `-Wall`: `logic`, `always_ff`, `always_comb`, `localparam`, `typedef enum logic [..]`,
  packed vectors. No interfaces, no structs, no classes, no `initial` in synthesizable files,
  no `$display` outside `ifndef SYNTHESIS`.
- Clock `clk`, synchronous active-high reset `rst`. One clock domain per block.
- Handshakes are valid/ready: a transfer happens on a rising edge where both are 1.
- Every block lives in `rtl/<block>/` with its top module named like the file
  (for example `rtl/sha1/sha1_core.sv` holds module `sha1_core`). Parameters have defaults that
  are small enough to synthesize and place on sky130 (the emulator may override them).
- Every block has a self-checking testbench `sim/<block>/tb_<top>.sv` that
  1. reads its stimulus from `sim/<block>/vectors.txt` (hex, one transaction per line),
  2. writes `trace.out` with one line per output transaction: `<cycle> <hex fields...>`,
  3. ends with `$finish` and prints `PASS` or `FAIL`.
  The same testbench runs on RTL (Verilator `--binary --timing`) and on the Yosys gate-level
  netlist (Icarus Verilog with Yosys `simcells.v`), and the two `trace.out` files must be identical.
- Cycle counts reported anywhere come from these simulations, never from estimates.
