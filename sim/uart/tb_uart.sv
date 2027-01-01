// Self-checking testbench for rtl/uart/uart.sv (plain Verilog-2005 style).
// vectors.txt commands (hex): see README in rtl/uart.
`timescale 1ns/1ps
module tb_uart;
  localparam DIV = 8;
  reg clk = 1'b0;
  reg rst = 1'b1;
  always #5 clk = ~clk;
  integer cyc = 0;
  always @(posedge clk) cyc <= cyc + 1;

  reg        tx_valid = 1'b0;
  reg  [7:0] tx_data  = 8'h00;
  reg        rx_ready = 1'b0;
  reg        loop     = 1'b1;
  reg        tb_rxd   = 1'b1;
  wire       tx_ready, txd, tx_busy, rx_valid, rx_frame_err, rx_overrun;
  wire [7:0] rx_data;
  wire       rxd = loop ? txd : tb_rxd;

  uart dut (
    .clk(clk), .rst(rst), .div(16'd8),
    .tx_valid(tx_valid), .tx_ready(tx_ready), .tx_data(tx_data), .txd(txd), .tx_busy(tx_busy),
    .rxd(rxd), .rx_valid(rx_valid), .rx_ready(rx_ready), .rx_data(rx_data),
    .rx_frame_err(rx_frame_err), .rx_overrun(rx_overrun));

  integer fo, errors = 0;
  integer ferr = 0, oerr = 0;
  always @(posedge clk) begin
    if (rx_frame_err) ferr <= ferr + 1;
    if (rx_overrun)   oerr <= oerr + 1;
  end

  // Independent decoder of the txd wire: checks bit timing and framing of every frame.
  reg [7:0] sentq [0:63];
  integer   sq_w = 0, sq_r = 0, frames = 0;
  integer   k, t0;
  reg [7:0] mb;
  initial begin
    @(negedge rst);
    forever begin
      @(posedge clk);
      if (txd == 1'b0) begin
        t0 = cyc;
        repeat (DIV/2) @(posedge clk);
        if (txd != 1'b0) begin errors = errors + 1; $display("tx start glitch @%0d", cyc); end
        for (k = 0; k < 8; k = k + 1) begin
          repeat (DIV) @(posedge clk);
          mb[k] = txd;
        end
        repeat (DIV) @(posedge clk);
        if (txd != 1'b1) begin errors = errors + 1; $display("tx bad stop @%0d", cyc); end
        if (mb !== sentq[sq_r[5:0]]) begin
          errors = errors + 1; $display("tx byte %h expected %h", mb, sentq[sq_r[5:0]]);
        end
        sq_r = sq_r + 1;
        frames = frames + 1;
        $fwrite(fo, "%0d 7 %h %0d\n", cyc, mb, cyc - t0);
        repeat (DIV/2 - 1) @(posedge clk);
      end
    end
  end

  task send_tx(input [7:0] d);
    begin
      @(negedge clk);
      while (!tx_ready) @(negedge clk);
      tx_valid = 1'b1; tx_data = d;
      sentq[sq_w[5:0]] = d; sq_w = sq_w + 1;
      @(negedge clk);
      tx_valid = 1'b0;
    end
  endtask

  task expect_rx(input [7:0] d);
    integer to;
    begin
      to = 0;
      @(negedge clk);
      while (!rx_valid && to < 4000) begin @(negedge clk); to = to + 1; end
      if (!rx_valid) begin errors = errors + 1; $display("rx timeout, want %h", d); end
      else begin
        $fwrite(fo, "%0d 2 %h\n", cyc, rx_data);
        if (rx_data !== d) begin errors = errors + 1; $display("rx %h want %h", rx_data, d); end
        rx_ready = 1'b1;
        @(negedge clk);
        rx_ready = 1'b0;
      end
    end
  endtask

  task drive_serial(input [7:0] d, input stopbit);
    integer i;
    begin
      @(negedge clk);
      tb_rxd = 1'b0; repeat (DIV) @(negedge clk);
      for (i = 0; i < 8; i = i + 1) begin tb_rxd = d[i]; repeat (DIV) @(negedge clk); end
      tb_rxd = stopbit; repeat (DIV) @(negedge clk);
      tb_rxd = 1'b1; repeat (2*DIV) @(negedge clk);
    end
  endtask

  integer fd, n;
  reg [8*128-1:0] line;
  reg [31:0] op, a, b;
  initial begin
    fd = $fopen("vectors.txt", "r");
    fo = $fopen("trace.out", "w");
    if (fd == 0) begin $display("FAIL: no vectors.txt"); $finish; end
    repeat (4) @(negedge clk);
    rst = 1'b0;
    op = 32'hffffffff;
    while (!$feof(fd) && op != 0) begin
      n = $fscanf(fd, "%h", op);
      if (n != 1) begin
        n = $fgets(line, fd);             // comment or blank line
        op = 32'hffffffff;
      end else
        n = $fscanf(fd, "%h %h\n", a, b);
      case (op)
        1: send_tx(a[7:0]);
        2: expect_rx(a[7:0]);
        3: drive_serial(a[7:0], b[0]);
        4: begin @(negedge clk); loop = a[0]; end
        5: repeat (a) @(negedge clk);
        6: begin
             $fwrite(fo, "%0d 6 %0d\n", cyc, ferr);
             if (ferr != a) begin errors = errors + 1; $display("frame errors %0d want %0d", ferr, a); end
           end
        8: begin
             $fwrite(fo, "%0d 8 %0d\n", cyc, oerr);
             if (oerr != a) begin errors = errors + 1; $display("overruns %0d want %0d", oerr, a); end
           end
        9: begin
             while (tx_busy) @(negedge clk);
             repeat (2*DIV) @(negedge clk);
             $fwrite(fo, "%0d 9 %0d\n", cyc, frames);
             if (frames != a) begin errors = errors + 1; $display("frames %0d want %0d", frames, a); end
           end
        default: ;
      endcase
    end
    $fclose(fo);
    if (errors == 0) $display("PASS"); else $display("FAIL (%0d errors)", errors);
    $finish;
  end

  initial begin
    #2000000;
    $display("FAIL: global timeout");
    $finish;
  end
endmodule
