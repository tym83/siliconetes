// Self-checking testbench for rtl/xbus (plain Verilog-2005 style).
// Slot 0: gpu_card H100 SXM5 (starts unplugged), slot 1: behavioural network card model,
// slot 2: gpu_card H100 PCIe (present at reset), slot 3: empty.
// vectors.txt: four hex fields per line "op a b c"; lines starting with '#' are comments.
//  1 slot fop arg  card fault injection (slot 1 accepts only 5 remove and 6 insert)
//  2 n             wait n cycles
//  3 tslot id      expect next descriptor, beat0[31:24] == tslot ({type, slot}), beat1 == id
//  4 slot addr d   firmware configuration write
//  5 slot addr d   firmware configuration read, expect d
//  6 sbe base lim  BAR window: a = slot<<2 | bar<<1 | enable
//  7 addr d        memory write through the windows
//  8 addr d err    memory read through the windows, expect d and err
//  9 up att        expect link_up and attached masks
//  a n             expect no descriptor for n cycles
//  b slot          software retrain
//  c slot n        expect Recovery count of slot
//  d slot v        expect GPU fault_irq of slot (0 or 2)
//  0               end
`timescale 1ns/1ps
module tb_xbus;
  reg clk = 1'b0;
  reg rst = 1'b1;
  always #5 clk = ~clk;
  integer cyc = 0;
  always @(posedge clk) cyc <= cyc + 1;

  // ---------------- DUT ----------------
  wire [3:0]   prsnt_n, req_valid, req_ready, cpl_valid, cpl_ur, present, link_up, attached;
  wire [11:0]  h2c_sym, c2h_sym, ltssm_state;
  wire         req_type, req_wr;
  wire [31:0]  req_addr, req_wdata;
  wire [127:0] cpl_data;
  wire [31:0]  n_recovery, n_timeout;
  reg  [3:0]   retrain = 4'h0;
  reg          sw_valid = 1'b0, sw_wr = 1'b0;
  reg  [1:0]   sw_slot = 2'd0;
  reg  [7:0]   sw_addr = 8'h0;
  reg  [31:0]  sw_wdata = 32'h0;
  wire         sw_ready, sw_rvalid, mm_ready, mm_rvalid, rsp_err;
  wire [31:0]  rsp_data;
  reg          win_we = 1'b0, win_bar = 1'b0, win_en = 1'b0;
  reg  [1:0]   win_slot = 2'd0;
  reg  [11:0]  win_base = 12'h0, win_limit = 12'h0;
  reg          mm_valid = 1'b0, mm_wr = 1'b0;
  reg  [31:0]  mm_addr = 32'h0, mm_wdata = 32'h0;
  wire         desc_valid, desc_last, desc_irq;
  wire [31:0]  desc_data;
  reg          desc_ready = 1'b0;

  xbus dut (
    .clk(clk), .rst(rst),
    .prsnt_n(prsnt_n), .h2c_sym(h2c_sym), .c2h_sym(c2h_sym),
    .req_valid(req_valid), .req_ready(req_ready), .req_type(req_type), .req_wr(req_wr),
    .req_addr(req_addr), .req_wdata(req_wdata),
    .cpl_valid(cpl_valid), .cpl_data(cpl_data), .cpl_ur(cpl_ur),
    .retrain(retrain), .ltssm_state(ltssm_state), .present(present), .link_up(link_up),
    .n_recovery(n_recovery), .n_timeout(n_timeout),
    .sw_valid(sw_valid), .sw_ready(sw_ready), .sw_slot(sw_slot), .sw_wr(sw_wr),
    .sw_addr(sw_addr), .sw_wdata(sw_wdata), .sw_rvalid(sw_rvalid),
    .win_we(win_we), .win_slot(win_slot), .win_bar(win_bar), .win_en(win_en),
    .win_base(win_base), .win_limit(win_limit),
    .mm_valid(mm_valid), .mm_ready(mm_ready), .mm_wr(mm_wr), .mm_addr(mm_addr), .mm_wdata(mm_wdata),
    .mm_rvalid(mm_rvalid), .rsp_data(rsp_data), .rsp_err(rsp_err),
    .desc_valid(desc_valid), .desc_ready(desc_ready), .desc_data(desc_data), .desc_last(desc_last),
    .desc_irq(desc_irq), .attached(attached));

  // ---------------- cards ----------------
  reg        fi_valid0 = 1'b0, fi_valid2 = 1'b0;
  reg  [2:0] fi_op = 3'd0;
  reg [15:0] fi_arg = 16'd0;
  wire       fault0, fault2;
  wire [7:0] xid0, xid2;

  gpu_card #(.DEVICE_ID(16'h2330), .START_PRESENT(0)) card0 (
    .clk(clk), .rst(rst), .prsnt_n(prsnt_n[0]), .h2c_sym(h2c_sym[2:0]), .c2h_sym(c2h_sym[2:0]),
    .req_valid(req_valid[0]), .req_ready(req_ready[0]), .req_type(req_type), .req_wr(req_wr),
    .req_addr(req_addr), .req_wdata(req_wdata),
    .cpl_valid(cpl_valid[0]), .cpl_data(cpl_data[31:0]), .cpl_ur(cpl_ur[0]),
    .fault_irq(fault0), .xid_code(xid0), .fi_valid(fi_valid0), .fi_op(fi_op), .fi_arg(fi_arg));

  gpu_card #(.DEVICE_ID(16'h2331), .START_PRESENT(1)) card2 (
    .clk(clk), .rst(rst), .prsnt_n(prsnt_n[2]), .h2c_sym(h2c_sym[8:6]), .c2h_sym(c2h_sym[8:6]),
    .req_valid(req_valid[2]), .req_ready(req_ready[2]), .req_type(req_type), .req_wr(req_wr),
    .req_addr(req_addr), .req_wdata(req_wdata),
    .cpl_valid(cpl_valid[2]), .cpl_data(cpl_data[95:64]), .cpl_ur(cpl_ur[2]),
    .fault_irq(fault2), .xid_code(xid2), .fi_valid(fi_valid2), .fi_op(fi_op), .fi_arg(fi_arg));

  // Slot 1: behavioural network card (function class network), placeholder vendor 0xC5C5.
  reg        nc_present = 1'b1, nc_up = 1'b0, nc_cv = 1'b0;
  reg  [2:0] nc_c2h = 3'd0, nc_cmd = 3'd0;
  reg [11:0] nc_bar0 = 12'h0;
  reg [31:0] nc_cd = 32'h0;
  wire       nc_ready = nc_present && nc_up && !nc_cv;
  function [31:0] nc_cfg;
    input [5:0] dw;
    case (dw)
      6'h00: nc_cfg = 32'h0001C5C5;
      6'h01: nc_cfg = {16'h0010, 13'd0, nc_cmd};
      6'h02: nc_cfg = 32'h02000001;              // Ethernet controller
      6'h04: nc_cfg = {nc_bar0, 20'h00000};      // 1 MiB BAR0
      6'h0D: nc_cfg = 32'h00000040;
      6'h10: nc_cfg = 32'h00025010;              // PCIe cap, next 0x50
      6'h14: nc_cfg = 32'hC5100009;              // card contract, last capability
      6'h15: nc_cfg = 32'h03100401;              // fw 3.16, 4 groups, class network
      6'h16: nc_cfg = 32'hA8137710;              // cilium.io v2alpha1..v2, networking.k8s.io v1
      6'h17: nc_cfg = 32'h77117412;              // discovery.k8s.io v1, gateway.networking.k8s.io v1beta1..v1
      default: nc_cfg = 32'h0;
    endcase
  endfunction
  always @(posedge clk) begin
    if (!nc_present) begin nc_c2h <= 3'd0; nc_up <= 1'b0; end
    else begin
      nc_c2h <= h2c_sym[5:3];
      if (h2c_sym[5:3] == 3'd3) nc_up <= 1'b1;
      else if (h2c_sym[5:3] == 3'd0 || h2c_sym[5:3] == 3'd1) nc_up <= 1'b0;
    end
    nc_cv <= 1'b0;
    if (req_valid[1] && nc_ready) begin
      nc_cv <= 1'b1;
      nc_cd <= req_type ? 32'hFFFFFFFF : nc_cfg(req_addr[7:2]);
      if (!req_type && req_wr && req_addr[7:2] == 6'h01) nc_cmd <= req_wdata[2:0];
      if (!req_type && req_wr && req_addr[7:2] == 6'h04) nc_bar0 <= req_wdata[31:20];
    end
  end
  assign prsnt_n[1]        = !nc_present;
  assign c2h_sym[5:3]      = nc_c2h;
  assign req_ready[1]      = nc_ready;
  assign cpl_valid[1]      = nc_cv;
  assign cpl_data[63:32]   = nc_cd;
  assign cpl_ur[1]         = req_type;
  // Slot 3: empty.
  assign prsnt_n[3]        = 1'b1;
  assign c2h_sym[11:9]     = 3'd0;
  assign req_ready[3]      = 1'b0;
  assign cpl_valid[3]      = 1'b0;
  assign cpl_data[127:96]  = 32'h0;
  assign cpl_ur[3]         = 1'b0;

  // ---------------- trace: link state changes and hot-plug timeline ----------------
  integer fo, fd, n, errors = 0, s;
  reg [11:0] st_d = 12'h0;
  reg [3:0]  pr_d = 4'h0, up_d = 4'h0;
  integer t_evt [0:3];
  initial for (s = 0; s < 4; s = s + 1) t_evt[s] = 0;
  always @(posedge clk) if (!rst) begin
    for (s = 0; s < 4; s = s + 1) begin
      if (ltssm_state[3*s +: 3] != st_d[3*s +: 3])
        $fwrite(fo, "%0d L %0d %0d +%0d\n", cyc, s, ltssm_state[3*s +: 3], cyc - t_evt[s]);
      if (present[s] != pr_d[s]) $fwrite(fo, "%0d P %0d %0d +%0d\n", cyc, s, present[s], cyc - t_evt[s]);
      if (link_up[s] != up_d[s]) $fwrite(fo, "%0d U %0d %0d +%0d\n", cyc, s, link_up[s], cyc - t_evt[s]);
    end
    st_d <= ltssm_state; pr_d <= present; up_d <= link_up;
  end

  // ---------------- command helpers ----------------
  integer to, k, first, last;
  reg [31:0] beats [0:9];
  task get_desc(input [7:0] tslot, input [31:0] id);
    begin
      to = 0; k = 0; first = 0;
      @(negedge clk);
      while (!desc_valid && to < 5000) begin @(negedge clk); to = to + 1; end
      if (!desc_valid) begin errors = errors + 1; $display("no descriptor, want %h", tslot); end
      else begin
        first = cyc;
        desc_ready = 1'b1;
        beats[0] = 0;
        while (desc_valid) begin
          beats[k] = desc_data;
          k = k + 1;
          if (desc_last) last = cyc;
          @(negedge clk);
        end
        desc_ready = 1'b0;
        $fwrite(fo, "%0d D", first);
        for (to = 0; to < k; to = to + 1) $fwrite(fo, " %h", beats[to]);
        $fwrite(fo, " +%0d +%0d\n", first - t_evt[beats[0][27:24]], last - t_evt[beats[0][27:24]]);
        if (beats[0][31:24] != tslot || (k > 1 && beats[1] != id)) begin
          errors = errors + 1; $display("@%0d descriptor %h/%h, want %h/%h", cyc, beats[0], beats[1], tslot, id);
        end
      end
    end
  endtask

  task cfg(input [1:0] sl, input wr, input [7:0] ad, input [31:0] d);
    begin
      @(negedge clk);
      sw_valid = 1; sw_slot = sl; sw_wr = wr; sw_addr = ad; sw_wdata = d;
      while (!sw_ready) @(negedge clk);
      @(negedge clk); sw_valid = 0;
      while (!sw_rvalid) @(negedge clk);
    end
  endtask

  task mem(input wr, input [31:0] ad, input [31:0] d);
    begin
      @(negedge clk);
      mm_valid = 1; mm_wr = wr; mm_addr = ad; mm_wdata = d;
      while (!mm_ready) @(negedge clk);
      @(negedge clk); mm_valid = 0;
      while (!mm_rvalid) @(negedge clk);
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
             @(negedge clk);
             t_evt[a[1:0]] = cyc + 1;
             $fwrite(fo, "%0d F %0d %0d %h\n", cyc + 1, a[1:0], b[2:0], c[15:0]);
             if (a == 1) nc_present = (b == 6);
             else begin
               fi_op = b[2:0]; fi_arg = c[15:0];
               if (a == 0) fi_valid0 = 1; else fi_valid2 = 1;
               @(negedge clk); fi_valid0 = 0; fi_valid2 = 0;
             end
           end
        2: repeat (a) @(negedge clk);
        3: get_desc(a[7:0], b);
        4: cfg(a[1:0], 1'b1, b[7:0], c);
        5: begin
             cfg(a[1:0], 1'b0, b[7:0], 32'h0);
             $fwrite(fo, "%0d C %0d %h %h %0d\n", cyc, a[1:0], b[7:0], rsp_data, rsp_err);
             if (rsp_data != c) begin errors = errors + 1; $display("@%0d cfg %0d/%h = %h want %h", cyc, a, b, rsp_data, c); end
           end
        6: begin
             @(negedge clk);
             win_we = 1; win_slot = a[3:2]; win_bar = a[1]; win_en = a[0]; win_base = b[11:0]; win_limit = c[11:0];
             @(negedge clk); win_we = 0;
           end
        7: mem(1'b1, a, b);
        8: begin
             mem(1'b0, a, 32'h0);
             $fwrite(fo, "%0d M %h %h %0d\n", cyc, a, rsp_data, rsp_err);
             if (rsp_data != b || rsp_err != c[0]) begin
               errors = errors + 1; $display("@%0d mem %h = %h/%0d want %h/%0d", cyc, a, rsp_data, rsp_err, b, c);
             end
           end
        9: begin
             $fwrite(fo, "%0d S %h %h\n", cyc, link_up, attached);
             if (link_up != a[3:0] || attached != b[3:0]) begin
               errors = errors + 1; $display("@%0d link %b att %b want %b %b", cyc, link_up, attached, a[3:0], b[3:0]);
             end
           end
        10: begin
              to = 0;
              while (to < a) begin
                @(negedge clk); to = to + 1;
                if (desc_valid) begin errors = errors + 1; $display("@%0d unexpected descriptor %h", cyc, desc_data); to = a; end
              end
            end
        11: begin @(negedge clk); retrain[a[1:0]] = 1; @(negedge clk); retrain = 4'h0; end
        12: begin
              $fwrite(fo, "%0d R %0d %0d\n", cyc, a[1:0], n_recovery[8*a[1:0] +: 8]);
              if (n_recovery[8*a[1:0] +: 8] != b[7:0]) begin
                errors = errors + 1; $display("recoveries %0d want %0d", n_recovery[8*a[1:0] +: 8], b);
              end
            end
        13: begin
              $fwrite(fo, "%0d I %0d %0d\n", cyc, a[1:0], (a == 0) ? fault0 : fault2);
              if (((a == 0) ? fault0 : fault2) != b[0]) begin
                errors = errors + 1; $display("@%0d fault_irq slot %0d != %0d", cyc, a, b);
              end
            end
        default: ;
      endcase
    end
    $fclose(fo);
    if (errors == 0) $display("PASS"); else $display("FAIL (%0d errors)", errors);
    $finish;
  end

  initial begin #20000000; $display("FAIL: global timeout"); $finish; end
endmodule
