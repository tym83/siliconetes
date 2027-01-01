// Self-checking testbench for reconciler (plain Verilog-2005 style: runs on RTL
// with Verilator and on the gate-level netlist with Icarus).
`timescale 1ns/1ps
module tb_reconciler;
  localparam MAXL = 4096;
  reg         clk = 1'b0, rst = 1'b1;
  reg         wr_en = 1'b0, wr_tbl = 1'b0, wr_vld = 1'b0;
  reg  [3:0]  wr_idx = 4'd0;
  reg  [31:0] wr_key = 32'd0, wr_spec = 32'd0;
  reg  [15:0] wr_rep = 16'd0;
  reg         kick = 1'b0;
  wire        act_ready;
  wire        wr_ready, busy, act_valid, done;
  wire [2:0]  act_op;
  wire [31:0] act_key, act_spec, act_arg;
  wire [15:0] pass_actions, pass_cycles;

  reconciler dut (
    .clk(clk), .rst(rst), .wr_en(wr_en), .wr_ready(wr_ready), .wr_tbl(wr_tbl), .wr_idx(wr_idx),
    .wr_vld(wr_vld), .wr_key(wr_key), .wr_spec(wr_spec), .wr_rep(wr_rep), .kick(kick), .busy(busy),
    .act_valid(act_valid), .act_ready(act_ready), .act_op(act_op), .act_key(act_key),
    .act_spec(act_spec), .act_arg(act_arg), .done(done), .pass_actions(pass_actions),
    .pass_cycles(pass_cycles)
  );

  always #5 clk = ~clk;

  integer cycle = 0;
  reg [15:0] lfsr = 16'hACE1;
  always @(posedge clk) begin
    cycle <= cycle + 1;
    lfsr  <= {lfsr[14:0], lfsr[15] ^ lfsr[13] ^ lfsr[12] ^ lfsr[10]};
  end

  // Vectors.
  reg [31:0] v0 [0:MAXL-1]; reg [31:0] v1 [0:MAXL-1]; reg [31:0] v2 [0:MAXL-1]; reg [31:0] v3 [0:MAXL-1];
  reg [31:0] v4 [0:MAXL-1]; reg [31:0] v5 [0:MAXL-1]; reg [31:0] v6 [0:MAXL-1];
  // Captured actions of the current kick.
  reg [2:0]  c_op [0:255]; reg [31:0] c_key [0:255]; reg [31:0] c_spec [0:255]; reg [31:0] c_arg [0:255];
  integer ncap = 0, ndone = 0, tr;
  integer stall_mode = 0;

  always @(posedge clk) begin
    if (!rst && act_valid && act_ready) begin
      c_op[ncap] <= act_op; c_key[ncap] <= act_key; c_spec[ncap] <= act_spec; c_arg[ncap] <= act_arg;
      ncap <= ncap + 1;
      $fwrite(tr, "%0d %h %h %h %h\n", cycle, act_op, act_key, act_spec, act_arg);
    end
    if (!rst && done) begin
      ndone <= ndone + 1;
      $fwrite(tr, "%0d 0 %h %h\n", cycle, pass_actions, pass_cycles);
    end
  end

  // Backpressure on the action stream in half of the kicks.
  assign act_ready = (stall_mode == 0) | lfsr[0];

  integer fd, n, nl, i, j, k, nexp, passes, errors, kicks, t0, maxcyc, empty_cyc;
  initial begin
    errors = 0; kicks = 0; nl = 0; maxcyc = 0; empty_cyc = 0;
    fd = $fopen("vectors.txt", "r");
    tr = $fopen("trace.out", "w");
    if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
    n = $fscanf(fd, "%h %h %h %h %h %h %h\n", v0[nl], v1[nl], v2[nl], v3[nl], v4[nl], v5[nl], v6[nl]);
    while (n == 7) begin
      nl = nl + 1;
      n = $fscanf(fd, "%h %h %h %h %h %h %h\n", v0[nl], v1[nl], v2[nl], v3[nl], v4[nl], v5[nl], v6[nl]);
    end
    $fclose(fd);
    repeat (3) @(negedge clk);
    rst <= 1'b0;
    @(negedge clk);
    i = 0;
    while (i < nl) begin
      if (v0[i] == 0) begin
        while (!wr_ready) @(negedge clk);
        wr_en <= 1'b1; wr_tbl <= v1[i][0]; wr_idx <= v2[i][3:0]; wr_vld <= v3[i][0];
        wr_key <= v4[i]; wr_spec <= v5[i]; wr_rep <= v6[i][15:0];
        @(negedge clk);
        wr_en <= 1'b0;
        i = i + 1;
      end else begin
        nexp = v1[i]; passes = v2[i][0] ? 2 : 1;
        stall_mode = kicks % 2;
        ncap = 0; ndone = 0; t0 = cycle;
        kick <= 1'b1; @(negedge clk);
        if (passes == 2) begin kick <= 1'b0; @(negedge clk); kick <= 1'b1; @(negedge clk); end
        kick <= 1'b0;
        while (ndone < passes) @(negedge clk);
        @(negedge clk);
        if (stall_mode == 0 && passes == 1) begin
          if (cycle - t0 > maxcyc) maxcyc = cycle - t0;
          if (nexp == 0) empty_cyc = pass_cycles;
        end
        if (ncap != nexp * passes) begin
          errors = errors + 1;
          $display("kick at line %0d: %0d actions, expected %0d", i, ncap, nexp * passes);
        end
        for (j = 0; j < nexp * passes && j < ncap; j = j + 1) begin
          k = i + 1 + j;
          if (v0[k] != 2 || c_op[j] != v1[k][2:0] || c_key[j] != v2[k] || c_spec[j] != v3[k] || c_arg[j] != v4[k]) begin
            errors = errors + 1;
            $display("kick at line %0d action %0d: got %h %h %h %h expected %h %h %h %h", i, j,
                     c_op[j], c_key[j], c_spec[j], c_arg[j], v1[k], v2[k], v3[k], v4[k]);
          end
        end
        kicks = kicks + 1;
        i = i + 1 + nexp * passes;
      end
    end
    $fclose(tr);
    $display("kicks=%0d pass_cycles_converged=%0d max_kick_to_done_cycles=%0d", kicks, empty_cyc, maxcyc);
    if (errors == 0 && kicks > 0) $display("PASS"); else $display("FAIL errors=%0d", errors);
    $finish;
  end
endmodule
