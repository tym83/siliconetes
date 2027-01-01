// uart: 8N1 console UART with transmit and receive FIFOs.
// One bit lasts `div` clock cycles (div >= 4). LSB first, one start bit, one stop bit.

/* verilator lint_off DECLFILENAME */
module uart_fifo #(
  parameter AW = 3,
  parameter W  = 8
) (
  input  logic         clk,
  input  logic         rst,
  input  logic         in_valid,
  output logic         in_ready,
  input  logic [W-1:0] in_data,
  output logic         out_valid,
  input  logic         out_ready,
  output logic [W-1:0] out_data
);
  logic [W-1:0] mem [0:(1<<AW)-1];
  logic [AW:0]  wp, rp;

  assign in_ready  = (wp - rp) != (AW+1)'(1 << AW);
  assign out_valid = wp != rp;
  assign out_data  = mem[rp[AW-1:0]];

  always_ff @(posedge clk) begin
    if (rst) begin
      wp <= '0;
      rp <= '0;
    end else begin
      if (in_valid && in_ready) begin
        mem[wp[AW-1:0]] <= in_data;
        wp <= wp + 1'b1;
      end
      if (out_valid && out_ready) rp <= rp + 1'b1;
    end
  end
endmodule
/* verilator lint_on DECLFILENAME */

module uart #(
  parameter FIFO_AW = 3
) (
  input  logic        clk,
  input  logic        rst,
  input  logic [15:0] div,          // clock cycles per bit
  // transmit byte stream (console output)
  input  logic        tx_valid,
  output logic        tx_ready,
  input  logic [7:0]  tx_data,
  output logic        txd,
  output logic        tx_busy,      // FIFO not empty or a frame on the wire
  // receive byte stream (console input)
  input  logic        rxd,
  output logic        rx_valid,
  input  logic        rx_ready,
  output logic [7:0]  rx_data,
  output logic        rx_frame_err, // one-cycle pulse: stop bit was 0, byte dropped
  output logic        rx_overrun    // one-cycle pulse: receive FIFO full, byte dropped
);
  // ---------------- transmit ----------------
  logic       txf_valid, txf_ready;
  logic [7:0] txf_data;
  logic [8:0] tx_shift;
  logic [3:0] tx_bits;
  logic [15:0] tx_cnt;

  uart_fifo #(.AW(FIFO_AW), .W(8)) u_txf (
    .clk(clk), .rst(rst),
    .in_valid(tx_valid), .in_ready(tx_ready), .in_data(tx_data),
    .out_valid(txf_valid), .out_ready(txf_ready), .out_data(txf_data));

  assign txf_ready = (tx_bits == 4'd0);
  assign tx_busy   = txf_valid || (tx_bits != 4'd0);

  always_ff @(posedge clk) begin
    if (rst) begin
      tx_shift <= 9'h1ff;
      tx_bits  <= 4'd0;
      tx_cnt   <= 16'd0;
      txd      <= 1'b1;
    end else if (tx_bits == 4'd0) begin
      txd <= 1'b1;
      if (txf_valid) begin
        tx_shift <= {1'b1, txf_data};
        tx_bits  <= 4'd10;
        tx_cnt   <= div - 16'd1;
        txd      <= 1'b0;
      end
    end else if (tx_cnt != 16'd0) begin
      tx_cnt <= tx_cnt - 16'd1;
    end else begin
      tx_bits  <= tx_bits - 4'd1;
      tx_shift <= {1'b1, tx_shift[8:1]};
      tx_cnt   <= div - 16'd1;
      txd      <= tx_shift[0];
    end
  end

  // ---------------- receive ----------------
  typedef enum logic [1:0] {RX_IDLE, RX_START, RX_DATA, RX_STOP} rx_state_t;
  rx_state_t   rx_st;
  logic [1:0]  rx_sync;
  logic [15:0] rx_cnt;
  logic [2:0]  rx_idx;
  logic [7:0]  rx_sh;
  logic        rxf_push, rxf_ready;
  logic        rx_in;

  assign rx_in = rx_sync[1];

  uart_fifo #(.AW(FIFO_AW), .W(8)) u_rxf (
    .clk(clk), .rst(rst),
    .in_valid(rxf_push), .in_ready(rxf_ready), .in_data(rx_sh),
    .out_valid(rx_valid), .out_ready(rx_ready), .out_data(rx_data));

  always_ff @(posedge clk) begin
    if (rst) begin
      rx_sync      <= 2'b11;
      rx_st        <= RX_IDLE;
      rx_cnt       <= 16'd0;
      rx_idx       <= 3'd0;
      rx_sh        <= 8'd0;
      rxf_push     <= 1'b0;
      rx_frame_err <= 1'b0;
      rx_overrun   <= 1'b0;
    end else begin
      rx_sync      <= {rx_sync[0], rxd};
      rxf_push     <= 1'b0;
      rx_frame_err <= 1'b0;
      rx_overrun   <= 1'b0;
      case (rx_st)
        RX_IDLE: if (!rx_in) begin
          rx_st  <= RX_START;
          rx_cnt <= {1'b0, div[15:1]} - 16'd1;   // to the middle of the start bit
        end
        RX_START: if (rx_cnt != 16'd0) rx_cnt <= rx_cnt - 16'd1;
          else if (rx_in) rx_st <= RX_IDLE;      // glitch, not a start bit
          else begin
            rx_st  <= RX_DATA;
            rx_cnt <= div - 16'd1;
            rx_idx <= 3'd0;
          end
        RX_DATA: if (rx_cnt != 16'd0) rx_cnt <= rx_cnt - 16'd1;
          else begin
            rx_sh  <= {rx_in, rx_sh[7:1]};
            rx_cnt <= div - 16'd1;
            rx_idx <= rx_idx + 3'd1;
            if (rx_idx == 3'd7) rx_st <= RX_STOP;
          end
        RX_STOP: if (rx_cnt != 16'd0) rx_cnt <= rx_cnt - 16'd1;
          else begin
            rx_st <= RX_IDLE;
            if (!rx_in) rx_frame_err <= 1'b1;
            else if (!rxf_ready) rx_overrun <= 1'b1;
            else rxf_push <= 1'b1;
          end
        default: rx_st <= RX_IDLE;
      endcase
    end
  end
endmodule
