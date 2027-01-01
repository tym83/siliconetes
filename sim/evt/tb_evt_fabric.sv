// Self-checking testbench for rtl/evt/evt_fabric.sv (plain Verilog-2005 style).
// vectors.txt: three hex fields per line "op a b"; lines starting with '#' are comments.
//  1 addr data  register write                 2 addr data  register read, expect data
//  3 mask 0     drive source levels = mask     4 idx 0      one-cycle pulse on source idx
//  5 n 0        wait n cycles                  6 irq kick   expect irq_cpu and kick mask
//  7 mask 0     pulse kick_ack mask            8 idx 0      raise source idx, measure latency
//                                                           to irq_cpu or kick (trace "lat")
//  0            end
`timescale 1ns/1ps
module tb_evt_fabric;
  reg clk = 1'b0;
  reg rst = 1'b1;
  always #5 clk = ~clk;
  integer cyc = 0;
  always @(posedge clk) cyc <= cyc + 1;

  reg  [15:0] src = 16'h0;
  reg         reg_valid = 1'b0, reg_wr = 1'b0;
  reg  [7:0]  reg_addr = 8'h0;
  reg  [31:0] reg_wdata = 32'h0;
  reg  [3:0]  kick_ack = 4'h0;
  wire        reg_rvalid, irq_cpu;
  wire [31:0] reg_rdata;
  wire [3:0]  kick;
  wire [15:0] pending;

  evt_fabric dut (
    .clk(clk), .rst(rst), .src(src),
    .reg_valid(reg_valid), .reg_wr(reg_wr), .reg_addr(reg_addr), .reg_wdata(reg_wdata),
    .reg_rvalid(reg_rvalid), .reg_rdata(reg_rdata),
    .irq_cpu(irq_cpu), .kick(kick), .kick_ack(kick_ack), .pending(pending));

  integer fo, fd, n, errors = 0, t0, to;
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
      if (n != 1) begin n = $fgets(line, fd); op = 32'hffffffff; end
      else n = $fscanf(fd, "%h %h\n", a, b);
      case (op)
        1: begin
             @(negedge clk); reg_valid = 1; reg_wr = 1; reg_addr = a[7:0]; reg_wdata = b;
             @(negedge clk); reg_valid = 0; reg_wr = 0;
           end
        2: begin
             @(negedge clk); reg_valid = 1; reg_wr = 0; reg_addr = a[7:0];
             @(negedge clk); reg_valid = 0;
             if (!reg_rvalid) begin errors = errors + 1; $display("no rvalid"); end
             $fwrite(fo, "%0d 2 %h %h\n", cyc, a[7:0], reg_rdata);
             if (reg_rdata !== b) begin
               errors = errors + 1; $display("@%0d read %h = %h want %h", cyc, a, reg_rdata, b);
             end
           end
        3: begin @(negedge clk); src = a[15:0]; end
        4: begin @(negedge clk); src[a[3:0]] = 1'b1; @(negedge clk); src[a[3:0]] = 1'b0; end
        5: repeat (a) @(negedge clk);
        6: begin
             $fwrite(fo, "%0d 6 %h %h\n", cyc, irq_cpu, kick);
             if (irq_cpu !== a[0] || kick !== b[3:0]) begin
               errors = errors + 1; $display("@%0d irq %b kick %b want %b %b", cyc, irq_cpu, kick, a[0], b[3:0]);
             end
           end
        7: begin @(negedge clk); kick_ack = a[3:0]; @(negedge clk); kick_ack = 4'h0; end
        8: begin
             @(negedge clk); src[a[3:0]] = 1'b1; t0 = cyc; to = 0;
             while (!irq_cpu && kick == 4'h0 && to < 100) begin @(posedge clk); #1; to = to + 1; end
             $fwrite(fo, "%0d 8 %h lat=%0d irq=%h kick=%h\n", cyc, a[3:0], cyc - t0, irq_cpu, kick);
             if (to >= 100) begin errors = errors + 1; $display("no interrupt from source %0d", a); end
           end
        default: ;
      endcase
    end
    $fclose(fo);
    if (errors == 0) $display("PASS"); else $display("FAIL (%0d errors)", errors);
    $finish;
  end

  initial begin #1000000; $display("FAIL: global timeout"); $finish; end
endmodule
