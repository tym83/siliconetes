# uart

Console UART of the Kubernetes computer: 8N1 transmit and receive with a FIFO on each side. The boot
controller prints its boot messages through the transmit FIFO, and the firmware uses the same port as the
machine's serial console.

One bit lasts `div` clock cycles (`div` >= 4, a run-time input). Bits go out LSB first between one start bit
and one stop bit. The receiver synchronizes `rxd` with two flip-flops, confirms the start bit in its middle
and samples every data bit in the middle of its bit time.

## Interface

| Port | Dir | Width | Meaning |
|---|---|---|---|
| `clk`, `rst` | in | 1 | clock, synchronous active-high reset |
| `div` | in | 16 | clock cycles per bit |
| `tx_valid` / `tx_ready` / `tx_data` | in / out / in | 1/1/8 | byte stream into the transmit FIFO |
| `txd` | out | 1 | serial output, idle high |
| `tx_busy` | out | 1 | transmit FIFO not empty or a frame on the wire |
| `rxd` | in | 1 | serial input (asynchronous) |
| `rx_valid` / `rx_ready` / `rx_data` | out / in / out | 1/1/8 | byte stream out of the receive FIFO |
| `rx_frame_err` | out | 1 | one-cycle pulse: the stop bit was 0, the byte was dropped |
| `rx_overrun` | out | 1 | one-cycle pulse: the receive FIFO was full, the byte was dropped |

Parameter `FIFO_AW` (default 3) sets both FIFO depths to `2**FIFO_AW` bytes.

## State machines

Transmit: idle (`tx_bits == 0`) -> load `{stop, data}` from the FIFO and drive the start bit -> ten bit
times, each `div` cycles -> idle. Receive: `RX_IDLE` (wait for a low level) -> `RX_START` (wait half a bit,
a high level here is a glitch and returns to idle) -> `RX_DATA` (eight samples, one per bit time) ->
`RX_STOP` (sample the stop bit, then push the byte, or pulse `rx_frame_err` or `rx_overrun`).

## Measured

All numbers come from `sim/uart/run.sh` with `div = 8` (`logs/rtl-b/uart.sim.log`).

- The testbench decodes `txd` with its own independent decoder; each frame spans 76 cycles from the detected
  start edge to the middle of the stop bit, which is 9.5 bit times as expected.
- Back-to-back bytes leave every 81 cycles: ten bit times of 8 cycles and one idle cycle, during which the
  transmitter loads the next byte from the FIFO.
- Tested: loopback of six bytes including 0x00 and 0xFF, externally driven frames, a frame with a zero stop
  bit (counted as a framing error and dropped), and ten bytes into an eight-byte receive FIFO (two overruns,
  the first eight bytes intact).
- Verilator `-Wall` lint clean (`logs/rtl-b/uart.lint.log`).
- Yosys 0.33 generic synthesis: 862 cells, 215 flip-flops (`logs/rtl-b/uart.yosys.log`).
- The testbench run on the flattened Yosys netlist with `simcells.v` produces a `trace.out` identical to
  the RTL run (`logs/rtl-b/uart.gl.log`).

Run: `sim/uart/run.sh`. Vector format: see the comment at the top of `sim/uart/vectors.txt`.
