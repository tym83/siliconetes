// Self-checking testbench for rtl/gpu/gpu_card.sv on its own (plain Verilog-2005 style).
// The testbench plays the host side of an xbus slot.
// vectors.txt: four hex fields per line "op a b c"; lines starting with '#' are comments.
//  1            train the link (TS1 x10, TS2 x10, IDL) and expect the card to accept requests
//  2 addr d     configuration read, expect d        3 addr d     configuration write
//  4 addr d ur  memory read, expect d and ur        5 addr d     memory write
//  6 fop arg    fault injection                     7 n          wait n cycles
//  8 irq xid    expect fault_irq and xid_code       9 pn sym     expect prsnt_n and c2h_sym
//  a sym n      host sends symbol sym for n cycles  0            end
`timescale 1ns/1ps
module tb_gpu_card;
  reg clk = 1'b0;
  reg rst = 1'b1;
  always #5 clk = ~clk;
  integer cyc = 0;
  always @(posedge clk) cyc <= cyc + 1;

  reg  [2:0]  h2c = 3'd0;
  reg         req_valid = 1'b0, req_type = 1'b0, req_wr = 1'b0;
  reg  [31:0] req_addr = 32'h0, req_wdata = 32'h0;
  reg         fi_valid = 1'b0;
  reg  [2:0]  fi_op = 3'd0;
  reg  [15:0] fi_arg = 16'h0;
  wire        prsnt_n, req_ready, cpl_valid, cpl_ur, fault_irq;
  wire [2:0]  c2h;
  wire [31:0] cpl_data;
  wire [7:0]  xid_code;

  gpu_card dut (
    .clk(clk), .rst(rst), .prsnt_n(prsnt_n), .h2c_sym(h2c), .c2h_sym(c2h),
    .req_valid(req_valid), .req_ready(req_ready), .req_type(req_type), .req_wr(req_wr),
    .req_addr(req_addr), .req_wdata(req_wdata),
    .cpl_valid(cpl_valid), .cpl_data(cpl_data), .cpl_ur(cpl_ur),
    .fault_irq(fault_irq), .xid_code(xid_code), .fi_valid(fi_valid), .fi_op(fi_op), .fi_arg(fi_arg));

  integer fo, fd, n, errors = 0, to;
  reg [31:0] rd;
  reg        ur;
  task xfer(input t, input w, input [31:0] ad, input [31:0] d);
    begin
      @(negedge clk);
      req_valid = 1; req_type = t; req_wr = w; req_addr = ad; req_wdata = d; to = 0;
      while (!req_ready && to < 100) begin @(negedge clk); to = to + 1; end
      @(negedge clk); req_valid = 0;
      if (to >= 100) begin errors = errors + 1; $display("@%0d card not ready", cyc); rd = 32'hFFFFFFFF; ur = 1; end
      else begin
        if (!cpl_valid) begin errors = errors + 1; $display("@%0d no completion", cyc); end
        rd = cpl_data; ur = cpl_ur;
      end
    end
  endtask

  reg [8*128-1:0] line;
  reg [31:0] op, a, b, c;
  initial begin
    fd = $fopen("vectors.txt", "r");
    fo = $fopen("trace.out", "w");
    if (fd == 0) begin $display("FAIL: no vectors.txt"); $finish; end
    repeat (4) @(negedge clk);
    rst = 1'b0;
    op = 32'hffffffff;
    while (!$feof(fd) && op != 0) begin
      n = $fscanf(fd, "%h", op);
      if (n != 1) begin n = $fgets(line, fd); op = 32'hffffffff; end
      else n = $fscanf(fd, "%h %h %h\n", a, b, c);
      case (op)
        1: begin
             @(negedge clk); h2c = 3'd1; repeat (10) @(negedge clk);
             h2c = 3'd2; repeat (10) @(negedge clk);
             h2c = 3'd3; repeat (2) @(negedge clk);
             $fwrite(fo, "%0d T %0d %0d\n", cyc, req_ready, c2h);
             if (!req_ready) begin errors = errors + 1; $display("link did not come up"); end
           end
        2: begin
             xfer(1'b0, 1'b0, a, 32'h0);
             $fwrite(fo, "%0d C %h %h\n", cyc, a[7:0], rd);
             if (rd != b) begin errors = errors + 1; $display("@%0d cfg %h = %h want %h", cyc, a, rd, b); end
           end
        3: xfer(1'b0, 1'b1, a, b);
        4: begin
             xfer(1'b1, 1'b0, a, 32'h0);
             $fwrite(fo, "%0d M %h %h %0d\n", cyc, a, rd, ur);
             if (rd != b || ur != c[0]) begin errors = errors + 1; $display("@%0d mem %h = %h/%0d want %h/%0d", cyc, a, rd, ur, b, c); end
           end
        5: xfer(1'b1, 1'b1, a, b);
        6: begin
             @(negedge clk); fi_valid = 1; fi_op = a[2:0]; fi_arg = b[15:0];
             @(negedge clk); fi_valid = 0;
             $fwrite(fo, "%0d F %0d %h\n", cyc, a[2:0], b[15:0]);
           end
        7: repeat (a) @(negedge clk);
        8: begin
             $fwrite(fo, "%0d I %0d %h\n", cyc, fault_irq, xid_code);
             if (fault_irq != a[0] || xid_code != b[7:0]) begin
               errors = errors + 1; $display("@%0d irq %0d xid %h want %0d %h", cyc, fault_irq, xid_code, a, b);
             end
           end
        9: begin
             $fwrite(fo, "%0d P %0d %0d\n", cyc, prsnt_n, c2h);
             if (prsnt_n != a[0] || c2h != b[2:0]) begin
               errors = errors + 1; $display("@%0d prsnt_n %0d sym %0d want %0d %0d", cyc, prsnt_n, c2h, a, b);
             end
           end
        10: begin @(negedge clk); h2c = a[2:0]; repeat (b) @(negedge clk); end
        default: ;
      endcase
    end
    $fclose(fo);
    if (errors == 0) $display("PASS"); else $display("FAIL (%0d errors)", errors);
    $finish;
  end

  initial begin #5000000; $display("FAIL: global timeout"); $finish; end
endmodule
