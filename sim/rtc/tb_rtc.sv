// Self-checking testbench for rtl/rtc/rtc.sv (plain Verilog-2005 style).
// vectors.txt: five hex fields per line "op a b c d"; lines starting with '#' are comments.
//  1 sec sub       set time              2 idx id sec sub  arm or renew a lease
//  3 idx           cancel a lease        4 n               wait n cycles
//  5 idx id        expect next EXPIRED event (pops it)    6 sec sub  expect current time
//  7 n             expect no EXPIRED event for n cycles   0         end
`timescale 1ns/1ps
module tb_rtc;
  reg clk = 1'b0;
  reg rst = 1'b1;
  always #5 clk = ~clk;
  integer cyc = 0;
  always @(posedge clk) cyc <= cyc + 1;

  reg         set_valid = 1'b0;
  reg  [31:0] set_sec = 0;
  reg  [3:0]  set_sub = 0;
  reg         ls_we = 1'b0, ls_arm = 1'b0, exp_ready = 1'b0;
  reg  [1:0]  ls_idx = 0;
  reg  [15:0] ls_id = 0;
  reg  [31:0] ls_exp_sec = 0;
  reg  [3:0]  ls_exp_sub = 0;
  wire [31:0] now_sec, exp_sec;
  wire [3:0]  now_sub, exp_sub, lease_armed;
  wire        tick_sub, tick_sec, exp_valid;
  wire [1:0]  exp_idx;
  wire [15:0] exp_id;

  rtc dut (
    .clk(clk), .rst(rst),
    .set_valid(set_valid), .set_sec(set_sec), .set_sub(set_sub),
    .now_sec(now_sec), .now_sub(now_sub), .tick_sub(tick_sub), .tick_sec(tick_sec),
    .ls_we(ls_we), .ls_idx(ls_idx), .ls_arm(ls_arm), .ls_id(ls_id),
    .ls_exp_sec(ls_exp_sec), .ls_exp_sub(ls_exp_sub), .lease_armed(lease_armed),
    .exp_valid(exp_valid), .exp_ready(exp_ready), .exp_idx(exp_idx), .exp_id(exp_id),
    .exp_sec(exp_sec), .exp_sub(exp_sub));

  // Reference model of when each lease should expire, to measure detection latency.
  reg  [35:0] m_exp   [0:3];
  reg         m_armed [0:3];
  integer     m_reach [0:3];
  integer     i;
  initial for (i = 0; i < 4; i = i + 1) begin m_armed[i] = 0; m_reach[i] = -1; m_exp[i] = 0; end
  always @(posedge clk) begin
    for (i = 0; i < 4; i = i + 1)
      if (m_armed[i] && m_reach[i] < 0 && {now_sec, now_sub} >= m_exp[i]) m_reach[i] = cyc;
  end

  integer fo, fd, n, errors = 0, to;
  reg [8*128-1:0] line;
  reg [31:0] op, a, b, c, d;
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
      else n = $fscanf(fd, "%h %h %h %h\n", a, b, c, d);
      case (op)
        1: begin
             @(negedge clk); set_valid = 1; set_sec = a; set_sub = b[3:0];
             @(negedge clk); set_valid = 0;
             for (i = 0; i < 4; i = i + 1) m_reach[i] = -1;
           end
        2: begin
             @(negedge clk); ls_we = 1; ls_arm = 1; ls_idx = a[1:0]; ls_id = b[15:0];
             ls_exp_sec = c; ls_exp_sub = d[3:0];
             m_armed[a[1:0]] = 1; m_exp[a[1:0]] = {c, d[3:0]}; m_reach[a[1:0]] = -1;
             @(negedge clk); ls_we = 0;
           end
        3: begin
             @(negedge clk); ls_we = 1; ls_arm = 0; ls_idx = a[1:0];
             m_armed[a[1:0]] = 0;
             @(negedge clk); ls_we = 0;
           end
        4: repeat (a) @(negedge clk);
        5: begin
             to = 0;
             @(negedge clk);
             while (!exp_valid && to < 100000) begin @(negedge clk); to = to + 1; end
             if (!exp_valid) begin errors = errors + 1; $display("no EXPIRED event, want id %h", b); end
             else begin
               $fwrite(fo, "%0d 5 %h %h %h %h latency=%0d\n", cyc, exp_idx, exp_id, exp_sec, exp_sub,
                       cyc - m_reach[exp_idx]);
               if (exp_idx != a[1:0] || exp_id != b[15:0]) begin
                 errors = errors + 1; $display("EXPIRED idx %h id %h, want %h %h", exp_idx, exp_id, a, b);
               end
               if ({exp_sec, exp_sub} < m_exp[exp_idx]) begin
                 errors = errors + 1; $display("EXPIRED early: id %h", exp_id);
               end
               m_armed[exp_idx] = 0;
               exp_ready = 1; @(negedge clk); exp_ready = 0;
             end
           end
        6: begin
             $fwrite(fo, "%0d 6 %h %h\n", cyc, now_sec, now_sub);
             if (now_sec != a || now_sub != b[3:0]) begin
               errors = errors + 1; $display("time %h.%h want %h.%h", now_sec, now_sub, a, b);
             end
           end
        7: begin
             to = 0;
             while (to < a) begin
               @(negedge clk); to = to + 1;
               if (exp_valid) begin errors = errors + 1; $display("unexpected EXPIRED id %h", exp_id); to = a; end
             end
             $fwrite(fo, "%0d 7 quiet\n", cyc);
           end
        default: ;
      endcase
    end
    $fclose(fo);
    if (errors == 0) $display("PASS"); else $display("FAIL (%0d errors)", errors);
    $finish;
  end

  initial begin #50000000; $display("FAIL: global timeout"); $finish; end
endmodule
