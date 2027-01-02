// Self-checking testbench of ose_top with a behavioural memory; runs on RTL (Verilator) and on
// the gate-level netlist (Icarus). Parameters: NSUB=8, KEYW=8 (the ASIC tile configuration).
`timescale 1ns/1ps
module tb_ose_top;
  localparam NSUB = 8;
  localparam KEYW = 8;
`ifdef RING_TEST
  // ring occupancy test: an 8-entry revision ring fills up, compaction makes room (vectors_ring.txt)
  localparam NV = 17;
  localparam EXP_REV = 12, EXP_COMPACT = 11;
  `define VEC_FILE "vectors_ring.txt"
  `define TRACE_FILE "trace_ring.out"
`else
  localparam NV = 22;
  localparam EXP_REV = 7, EXP_COMPACT = 5;
  `define VEC_FILE "vectors.txt"
  `define TRACE_FILE "trace.out"
`endif
  localparam MEMW = 2048;
  // memory map (words)
  localparam B_CMDK = 0, B_SUBS = 8, B_HT = 80, N_HT = 64, B_DIR = 144, N_DIR = 32,
             B_DFREE = 208, B_SFREE = 240, N_SLOT = 64, B_KEYS = 304, B_SLOT = 560, B_RING = 1072,
`ifdef RING_TEST
             N_RING = 8;
`else
             N_RING = 64;
`endif

  reg clk = 0, rst = 1;
  always #5 clk = ~clk;

  reg         cmd_valid = 0;
  wire        cmd_ready;
  reg  [3:0]  cmd_op = 0;
  reg  [15:0] cmd_len = 0;
  reg  [63:0] cmd_rev = 0, cmd_vptr = 0, cmd_lease = 0, cmd_rev2 = 0;
  reg  [31:0] cmd_vlen = 0, cmd_arg = 0;
  wire        resp_valid, resp_last, ev_valid, mem_req, mem_we;
  wire [3:0]  resp_status;
  wire [63:0] resp_rev, rec_rev, rec_crev, rec_lease, rec_vptr, ev_rev, cur_rev, compact_rev, mem_wdata;
  wire [31:0] resp_slot, resp_dir, rec_prev, rec_vlen, rec_flags, resp_count, ev_slot, slots_used,
              keys_used, mem_addr;
  wire [NSUB-1:0] ev_match;
  wire        mem_ack;
  wire [63:0] mem_rdata;

  ose_top dut (
    .clk(clk), .rst(rst),
    .base_ht(B_HT), .ht_mask(N_HT - 1), .base_dir(B_DIR), .base_keys(B_KEYS), .max_dir(N_DIR),
    .base_slot(B_SLOT), .max_slot(N_SLOT), .base_ring(B_RING), .ring_mask(N_RING - 1),
    .base_subs(B_SUBS), .base_cmdk(B_CMDK), .base_sfree(B_SFREE), .base_dfree(B_DFREE),
    .cmd_valid(cmd_valid), .cmd_ready(cmd_ready), .cmd_op(cmd_op), .cmd_len(cmd_len),
    .cmd_rev(cmd_rev), .cmd_vptr(cmd_vptr), .cmd_vlen(cmd_vlen), .cmd_lease(cmd_lease),
    .cmd_arg(cmd_arg), .cmd_rev2(cmd_rev2),
    .resp_valid(resp_valid), .resp_ready(1'b1), .resp_status(resp_status), .resp_last(resp_last),
    .resp_rev(resp_rev), .resp_slot(resp_slot), .resp_dir(resp_dir), .rec_rev(rec_rev),
    .rec_crev(rec_crev), .rec_prev(rec_prev), .rec_lease(rec_lease), .rec_vptr(rec_vptr),
    .rec_vlen(rec_vlen), .rec_flags(rec_flags), .resp_count(resp_count),
    .ev_valid(ev_valid), .ev_ready(1'b1), .ev_rev(ev_rev), .ev_slot(ev_slot), .ev_match(ev_match),
    .cur_rev(cur_rev), .compact_rev(compact_rev), .slots_used(slots_used), .keys_used(keys_used),
    .mem_req(mem_req), .mem_we(mem_we), .mem_addr(mem_addr), .mem_wdata(mem_wdata),
    .mem_ack(mem_ack), .mem_rdata(mem_rdata)
  );

  reg [63:0] mem [0:MEMW-1];
  reg [63:0] vec [0:NV-1][0:12];
  integer i, j, fd, fo, rc, errors, cycle, vi;
  reg [63:0] t0, t1, t2, t3, t4, t5, t6, t7, t8, t9, t10, t11, t12;
  reg ack_prev;
  reg [1:0] phase;          // 0 load, 1 wait accept, 2 wait last response, 3 done
  reg done;

  // memory with latency 1, same protocol as emu/chip/chip.cpp: ack is raised for one cycle in
  // response to a request, the RTL drops the request on the ack edge
  assign mem_ack   = mem_req && !ack_prev;
  assign mem_rdata = mem[mem_addr[10:0]];

  always @(posedge clk) begin
    if (rst) begin
      ack_prev <= 1'b0;
    end else begin
      ack_prev <= mem_ack;
      if (mem_ack && mem_we) mem[mem_addr[10:0]] <= mem_wdata;
    end
  end

  // command driver and response checker
  always @(posedge clk) begin
    cycle = cycle + 1;
    if (!rst && !done) begin
      if (resp_valid) begin
        $fwrite(fo, "%0d R %h %h %h %h %h %h %h %h %h %h\n", cycle, resp_status, resp_last, resp_rev,
                resp_slot, resp_dir, rec_rev, rec_crev, rec_vptr, rec_flags, resp_count);
      end
      if (ev_valid) $fwrite(fo, "%0d E %h %h %h\n", cycle, ev_rev, ev_slot, ev_match);
      case (phase)
        2'd0: begin
          for (j = 0; j < KEYW; j = j + 1) mem[B_CMDK + j] <= (j < 4) ? vec[vi][9 + j] : 64'd0;
          cmd_op <= vec[vi][0][3:0]; cmd_len <= vec[vi][1][15:0]; cmd_rev <= vec[vi][2];
          cmd_vptr <= vec[vi][3]; cmd_vlen <= vec[vi][4][31:0]; cmd_lease <= vec[vi][5];
          cmd_arg <= vec[vi][6][31:0]; cmd_rev2 <= vec[vi][7];
          cmd_valid <= 1'b1;
          phase <= 2'd1;
        end
        2'd1: if (cmd_ready) begin cmd_valid <= 1'b0; phase <= 2'd2; end
        2'd2: if (resp_valid && resp_last) begin
          if (resp_status != vec[vi][8][3:0]) begin
            errors = errors + 1;
            $display("vector %0d: status %0d, expected %0d", vi, resp_status, vec[vi][8][3:0]);
          end
          if (vi == NV - 1) begin done <= 1'b1; phase <= 2'd3; end
          else begin vi <= vi + 1; phase <= 2'd0; end
        end
        default: ;
      endcase
    end
  end

  initial begin
    for (i = 0; i < MEMW; i = i + 1) mem[i] = 0;
    cycle = 0; errors = 0; vi = 0; phase = 0; done = 0; ack_prev = 0;
    fd = $fopen(`VEC_FILE, "r");
    fo = $fopen(`TRACE_FILE, "w");
    for (i = 0; i < NV; i = i + 1) begin
      rc = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h %h %h\n",
                   t0, t1, t2, t3, t4, t5, t6, t7, t8, t9, t10, t11, t12);
      vec[i][0] = t0; vec[i][1] = t1; vec[i][2] = t2; vec[i][3] = t3; vec[i][4] = t4;
      vec[i][5] = t5; vec[i][6] = t6; vec[i][7] = t7; vec[i][8] = t8; vec[i][9] = t9;
      vec[i][10] = t10; vec[i][11] = t11; vec[i][12] = t12;
    end
    repeat (4) @(posedge clk);
    @(negedge clk);
    rst = 0;
    while (!done && cycle < 200000) @(posedge clk);
    repeat (2) @(posedge clk);
    $fwrite(fo, "final rev=%0d compact=%0d slots=%0d keys=%0d done=%0d\n", cur_rev, compact_rev,
            slots_used, keys_used, done);
    $fclose(fo);
    if (done && errors == 0 && cur_rev == EXP_REV && compact_rev == EXP_COMPACT) $display("PASS");
    else $display("FAIL errors=%0d rev=%0d compact=%0d done=%0d", errors, cur_rev, compact_rev, done);
    $finish;
  end
endmodule
