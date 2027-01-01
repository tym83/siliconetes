// Self-checking testbench for netcard (plain Verilog-2005 style: runs on RTL
// with Verilator and on the gate-level netlist with Icarus). Headers of
// consecutive vector lines are sent back to back, one per cycle.
`timescale 1ns/1ps
module tb_netcard;
  localparam MAXL = 8192;
  localparam FLWAIT = 16;   // let the flow-log FIFO drain before the consumer changes state
  reg         clk = 1'b0, rst = 1'b1;
  reg         prog_valid = 1'b0;
  reg  [2:0]  prog_tbl = 3'd0;
  reg  [9:0]  prog_addr = 10'd0;
  reg  [79:0] prog_data = 80'd0;
  reg         hdr_valid = 1'b0;
  reg  [31:0] hdr_src = 0, hdr_dst = 0;
  reg  [7:0]  hdr_proto = 0;
  reg  [15:0] hdr_sport = 0, hdr_dport = 0, now = 0;
  reg         fl_ready = 1'b1;
  reg  [7:0]  cnt_addr = 8'd0;
  wire        out_valid, out_svc_hit, out_aff_hit, fl_valid;
  wire [1:0]  out_verdict, out_svc, out_ep;
  wire [31:0] out_dst, cnt_data;
  wire [15:0] out_dport, out_src_id, out_dst_id;
  wire [153:0] fl_data;

  netcard dut (
    .clk(clk), .rst(rst), .prog_valid(prog_valid), .prog_tbl(prog_tbl), .prog_addr(prog_addr),
    .prog_data(prog_data), .hdr_valid(hdr_valid), .hdr_src(hdr_src), .hdr_dst(hdr_dst),
    .hdr_proto(hdr_proto), .hdr_sport(hdr_sport), .hdr_dport(hdr_dport), .now(now),
    .out_valid(out_valid), .out_verdict(out_verdict), .out_dst(out_dst), .out_dport(out_dport),
    .out_svc_hit(out_svc_hit), .out_svc(out_svc), .out_ep(out_ep), .out_aff_hit(out_aff_hit),
    .out_src_id(out_src_id), .out_dst_id(out_dst_id), .fl_valid(fl_valid), .fl_ready(fl_ready),
    .fl_data(fl_data), .cnt_addr(cnt_addr), .cnt_data(cnt_data)
  );

  always #5 clk = ~clk;
  integer cycle = 0;
  always @(posedge clk) cycle <= cycle + 1;

  reg [79:0] v0 [0:MAXL-1]; reg [79:0] v1 [0:MAXL-1]; reg [79:0] v2 [0:MAXL-1]; reg [79:0] v3 [0:MAXL-1];
  reg [79:0] v4 [0:MAXL-1]; reg [79:0] v5 [0:MAXL-1]; reg [79:0] v6 [0:MAXL-1]; reg [79:0] v7 [0:MAXL-1];
  reg [79:0] v8 [0:MAXL-1]; reg [79:0] v9 [0:MAXL-1]; reg [79:0] v10 [0:MAXL-1]; reg [79:0] v11 [0:MAXL-1];
  integer pkl [0:MAXL-1];      // header number -> vector line
  integer tr, errors = 0, npk = 0, nout = 0, nfl = 0, flp = 0, t_in0 = 0, lat = -1, ln;
  reg [153:0] fexp;
  reg [15:0]  misc;

  // Check every header result in order.
  always @(posedge clk) begin
    if (!rst && out_valid) begin
      ln = pkl[nout];
      misc = {3'd0, out_svc_hit, 3'd0, out_aff_hit, 2'd0, out_svc, 2'd0, out_ep};
      if (lat < 0) lat = cycle - t_in0;
      $fwrite(tr, "%0d 0 %h %h %h %h %h\n", cycle, out_verdict, out_dst, out_dport, misc, {out_src_id, out_dst_id});
      if (out_verdict != v7[ln][1:0] || out_dst != v8[ln][31:0] || out_dport != v9[ln][15:0] ||
          misc != v10[ln][15:0] || {out_src_id, out_dst_id} != v11[ln][31:0]) begin
        errors = errors + 1;
        if (errors < 10)
          $display("header %0d: got %h %h %h %h %h expected %h %h %h %h %h", nout, out_verdict, out_dst,
                   out_dport, misc, {out_src_id, out_dst_id}, v7[ln][1:0], v8[ln][31:0], v9[ln][15:0],
                   v10[ln][15:0], v11[ln][31:0]);
      end
      nout = nout + 1;
    end
    // Flow-log records: the next header whose record is expected.
    if (!rst && fl_valid && fl_ready) begin
      while (flp < npk && v10[pkl[flp]][16] == 1'b0) flp = flp + 1;
      ln = pkl[flp];
      fexp = {v1[ln][31:0], v2[ln][31:0], v3[ln][7:0], v4[ln][15:0], v5[ln][15:0], v7[ln][1:0],
              v8[ln][31:0], v9[ln][15:0]};
      $fwrite(tr, "%0d 1 %h\n", cycle, fl_data);
      if (flp >= npk || fl_data != fexp) begin
        errors = errors + 1;
        if (errors < 10) $display("flow record %0d: got %h expected %h", nfl, fl_data, fexp);
      end
      flp = flp + 1;
      nfl = nfl + 1;
    end
  end

  integer fd, n, nl, i, pend, expfl;
  initial begin
    tr = $fopen("trace.out", "w");
    fd = $fopen("vectors.txt", "r");
    if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
    nl = 0; expfl = 0;
    n = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h %h\n", v0[nl], v1[nl], v2[nl], v3[nl], v4[nl],
                v5[nl], v6[nl], v7[nl], v8[nl], v9[nl], v10[nl], v11[nl]);
    while (n == 12) begin
      if (v0[nl] == 1) begin pkl[npk] = nl; npk = npk + 1; if (v10[nl][16]) expfl = expfl + 1; end
      nl = nl + 1;
      n = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h %h\n", v0[nl], v1[nl], v2[nl], v3[nl], v4[nl],
                  v5[nl], v6[nl], v7[nl], v8[nl], v9[nl], v10[nl], v11[nl]);
    end
    $fclose(fd);
    repeat (3) @(negedge clk);
    rst <= 1'b0;
    @(negedge clk);
    pend = 0;
    for (i = 0; i < nl; i = i + 1) begin
      if (v0[i] != 1 && pend) begin            // drain the pipeline before table or port changes
        repeat (8) @(negedge clk);
        pend = 0;
      end
      if (v0[i] == 0) begin
        prog_valid <= 1'b1; prog_tbl <= v1[i][2:0]; prog_addr <= v2[i][9:0]; prog_data <= v3[i];
        @(negedge clk);
        prog_valid <= 1'b0;
      end else if (v0[i] == 1) begin
        if (t_in0 == 0) t_in0 = cycle;
        hdr_valid <= 1'b1; hdr_src <= v1[i][31:0]; hdr_dst <= v2[i][31:0]; hdr_proto <= v3[i][7:0];
        hdr_sport <= v4[i][15:0]; hdr_dport <= v5[i][15:0]; now <= v6[i][15:0];
        @(negedge clk);
        if (i + 1 >= nl || v0[i + 1] != 1) hdr_valid <= 1'b0;
        pend = 1;
      end else if (v0[i] == 2) begin
        cnt_addr <= v1[i][7:0];
        @(negedge clk); @(negedge clk);
        $fwrite(tr, "%0d 2 %h %h\n", cycle, cnt_addr, cnt_data);
        if (cnt_data != v2[i][31:0]) begin
          errors = errors + 1;
          $display("counter %h: got %0d expected %0d", v1[i][7:0], cnt_data, v2[i][31:0]);
        end
      end else if (v0[i] == 4) begin
        repeat (FLWAIT) @(negedge clk);
        fl_ready <= v1[i][0];
        @(negedge clk);
      end
    end
    repeat (20) @(negedge clk);
    $fclose(tr);
    $display("headers=%0d results=%0d flow_records=%0d (expected %0d) latency_cycles=%0d", npk, nout, nfl, expfl, lat);
    if (errors == 0 && nout == npk && nfl == expfl && npk > 0) $display("PASS"); else $display("FAIL errors=%0d", errors);
    $finish;
  end
endmodule
