// Self-checking testbench for sched_core (plain Verilog-2005 style: runs on RTL
// with Verilator and on the gate-level netlist with Icarus).
`timescale 1ns/1ps
module tb_sched_core;
  reg         clk = 1'b0, rst = 1'b1;
  reg         wr_en = 1'b0;
  reg  [3:0]  wr_idx = 4'd0;
  reg  [19:0] wr_cpu_free = 0, wr_mem_free = 0, wr_cpu_recip = 0, wr_mem_recip = 0;
  reg  [7:0]  wr_gpu_free = 0;
  reg  [31:0] wr_labels = 0;
  reg  [15:0] wr_taints = 0;
  reg         wr_node_ready = 0, wr_node_unsched = 0;
  reg         req_valid = 1'b0, req_assume = 1'b0, res_ready = 1'b1;
  reg  [19:0] req_cpu = 0, req_mem = 0;
  reg  [7:0]  req_gpu = 0;
  reg  [31:0] req_labels = 0;
  reg  [15:0] req_tols = 0;
  wire        wr_ready, req_ready, res_valid, res_none;
  wire [3:0]  res_node;
  wire [6:0]  res_score;
  wire [15:0] res_cycles;

  sched_core dut (
    .clk(clk), .rst(rst), .wr_en(wr_en), .wr_ready(wr_ready), .wr_idx(wr_idx),
    .wr_cpu_free(wr_cpu_free), .wr_mem_free(wr_mem_free), .wr_gpu_free(wr_gpu_free),
    .wr_cpu_recip(wr_cpu_recip), .wr_mem_recip(wr_mem_recip), .wr_labels(wr_labels),
    .wr_taints(wr_taints), .wr_node_ready(wr_node_ready), .wr_node_unsched(wr_node_unsched),
    .req_valid(req_valid), .req_ready(req_ready), .req_cpu(req_cpu), .req_mem(req_mem),
    .req_gpu(req_gpu), .req_labels(req_labels), .req_tols(req_tols), .req_assume(req_assume),
    .res_valid(res_valid), .res_ready(res_ready), .res_none(res_none), .res_node(res_node),
    .res_score(res_score), .res_cycles(res_cycles)
  );

  always #5 clk = ~clk;
  integer cycle = 0;
  always @(posedge clk) cycle <= cycle + 1;

  integer fd, tr, n, errors, pods, writes;
  reg [31:0] f0, f1, f2, f3, f4, f5, f6, f7, f8, f9, f10;
  initial begin
    errors = 0; pods = 0; writes = 0;
    fd = $fopen("vectors.txt", "r");
    tr = $fopen("trace.out", "w");
    if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
    repeat (3) @(negedge clk);
    rst <= 1'b0;
    @(negedge clk);
    n = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h\n", f0, f1, f2, f3, f4, f5, f6, f7, f8, f9, f10);
    while (n == 11) begin
      if (f0 == 0) begin
        while (!wr_ready) @(negedge clk);
        wr_en <= 1'b1; wr_idx <= f1[3:0]; wr_cpu_free <= f2[19:0]; wr_mem_free <= f3[19:0];
        wr_gpu_free <= f4[7:0]; wr_cpu_recip <= f5[19:0]; wr_mem_recip <= f6[19:0];
        wr_labels <= f7; wr_taints <= f8[15:0]; wr_node_ready <= f9[0]; wr_node_unsched <= f10[0];
        @(negedge clk);
        wr_en <= 1'b0;
        writes = writes + 1;
      end else begin
        while (!req_ready) @(negedge clk);
        req_valid <= 1'b1; req_cpu <= f1[19:0]; req_mem <= f2[19:0]; req_gpu <= f3[7:0];
        req_labels <= f4; req_tols <= f5[15:0]; req_assume <= f6[0];
        @(negedge clk);
        req_valid <= 1'b0;
        while (!res_valid) @(negedge clk);
        $fwrite(tr, "%0d %h %h %h %h\n", cycle, res_none, res_node, res_score, res_cycles);
        if (res_none !== f7[0] || (!f7[0] && (res_node !== f8[3:0] || res_score !== f9[6:0]))) begin
          errors = errors + 1;
          $display("pod %0d: got none=%h node=%h score=%h, expected none=%h node=%h score=%h",
                   pods, res_none, res_node, res_score, f7[0], f8[3:0], f9[6:0]);
        end
        pods = pods + 1;
        @(negedge clk);
      end
      n = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h\n", f0, f1, f2, f3, f4, f5, f6, f7, f8, f9, f10);
    end
    $fclose(fd); $fclose(tr);
    $display("pods=%0d node_writes=%0d cycles_per_pod=%0d", pods, writes, res_cycles);
    if (errors == 0 && pods >= 1000) $display("PASS"); else $display("FAIL errors=%0d", errors);
    $finish;
  end
endmodule
