// boot_ctrl with SIG=1: the fused LMS public key must accept the signature of the measured image.
// Scenarios (gen_boot_sig.py): 0 valid -> SERVING, replay base after the signature; 1 bundle changed,
// 2 signature corrupted, 3 signed by another key -> HALT E8 "SIG BAD"; 4 NVM stops answering inside
// the signature -> HALT E4.
`timescale 1ns/1ps
module tb_boot_sig;
  reg clk = 0, rst = 1, pwr_good = 0;
  always #5 clk = ~clk;
  integer cyc = 0;
  always @(posedge clk) cyc <= cyc + 1;
  reg  [127:0] pk_i; reg [255:0] root, want_digest; reg [15:0] want_base;
  wire rst_io, rst_mem, rst_ose, rst_cpu, bist_active, sram_en, sram_we;
  wire [5:0] sram_addr, bist_fail_addr; wire [7:0] sram_wdata; reg [7:0] sram_rdata = 0;
  wire nvm_req_valid; wire [15:0] nvm_req_addr, ose_replay_base;
  reg nvm_rsp_valid = 0; reg [31:0] nvm_rsp_data = 0;
  wire ose_replay_req, ose_replay_blank; reg ose_replay_done = 0;
  wire [3:0] boot_step, boot_err; wire serving, halted, con_valid; wire [255:0] meas_digest;
  wire [7:0] con_data; wire [2:0] sig_err; wire [15:0] sig_blocks;
  reg dead = 0;

  boot_ctrl #(.SIG(1), .TMR_W(20), .TO_REPLAY(4096)) dut (
    .clk(clk), .rst(rst), .pwr_good(pwr_good),
    .rst_io(rst_io), .rst_mem(rst_mem), .rst_ose(rst_ose), .rst_cpu(rst_cpu),
    .bist_active(bist_active), .sram_en(sram_en), .sram_we(sram_we), .sram_addr(sram_addr),
    .sram_wdata(sram_wdata), .sram_rdata(sram_rdata), .bist_fail_addr(bist_fail_addr),
    .nvm_present(1'b1), .nvm_req_valid(nvm_req_valid), .nvm_req_ready(1'b1),
    .nvm_req_addr(nvm_req_addr), .nvm_rsp_valid(nvm_rsp_valid), .nvm_rsp_data(nvm_rsp_data),
    .otp_ref(root), .otp_pk_i(pk_i), .otp_blank_ok(1'b0),
    .ose_replay_req(ose_replay_req), .ose_replay_blank(ose_replay_blank),
    .ose_replay_base(ose_replay_base), .ose_replay_done(ose_replay_done), .ose_replay_err(1'b0),
    .boot_step(boot_step), .boot_err(boot_err), .serving(serving), .halted(halted),
    .meas_digest(meas_digest), .sig_err(sig_err), .sig_blocks(sig_blocks),
    .con_valid(con_valid), .con_ready(1'b1), .con_data(con_data));

  reg [7:0] sram [0:63];
  always @(posedge clk) if (sram_en) begin
    if (sram_we) sram[sram_addr] <= sram_wdata;
    sram_rdata <= sram[sram_addr];
  end
  // NVM, 3-cycle latency; `dead` stops answering at word 2 + 32 + 300
  reg [31:0] nvm [0:1023];
  reg [15:0] a1 = 0, a2 = 0; reg v1 = 0, v2 = 0;
  always @(posedge clk) begin
    v1 <= nvm_req_valid && !(dead && nvm_req_addr >= 16'd334);
    a1 <= nvm_req_addr; v2 <= v1; a2 <= a1;
    nvm_rsp_valid <= v2; nvm_rsp_data <= nvm[a2[9:0]];
  end
  reg [15:0] seen_base = 0; integer ot = 0;
  always @(posedge clk) begin
    ose_replay_done <= 0;
    if (!ose_replay_req) ot <= 0;
    else begin if (ot == 0) seen_base <= ose_replay_base; ot <= ot + 1; if (ot == 20) ose_replay_done <= 1; end
  end
  integer fo, fi, r, n, errors = 0, t0;
  reg [3:0] step_d = 0;
  always @(posedge clk) begin
    if (!rst && boot_step != step_d) $fwrite(fo, "%0d S %h %h +%0d\n", cyc, boot_step, boot_err, cyc - t0);
    step_d <= boot_step;
    if (con_valid) $write("%c", con_data);
  end
  task scenario(input integer img, input integer kill, input [3:0] st, input [3:0] er);
    reg [8*16-1:0] fname;
    begin
      $sformat(fname, "nvm%0d.hex", img);
      $readmemh(fname, nvm);
      dead = kill;
      rst = 1; pwr_good = 0; repeat (4) @(posedge clk); @(negedge clk) rst = 0; t0 = cyc; pwr_good = 1;
      while (!serving && !halted && cyc - t0 < 400000) @(negedge clk);
      repeat (16) @(negedge clk);
      $fwrite(fo, "%0d E %h %h sig_err=%0d sig_blocks=%0d base=%h digest=%h\n", cyc, boot_step, boot_err,
              sig_err, sig_blocks, seen_base, meas_digest);
      if (boot_step != st || boot_err != er) begin
        errors = errors + 1; $display("scenario %0d: step %h err %h, want %h %h", img, boot_step, boot_err, st, er);
      end
      if (st == 4'h7 && (seen_base != want_base || meas_digest != want_digest)) begin
        errors = errors + 1; $display("scenario %0d: base %h digest mismatch", img, seen_base);
      end
    end
  endtask
  initial begin
    fo = $fopen("boot_sig.trace", "w");
    fi = $fopen("boot_sig.txt", "r");
    r = $fscanf(fi, "%h %h %h %h\n", pk_i, root, want_base, want_digest);
    scenario(0, 0, 4'h7, 4'h0);
    scenario(1, 0, 4'hf, 4'h8);
    scenario(2, 0, 4'hf, 4'h8);
    scenario(3, 0, 4'hf, 4'h8);
    scenario(0, 1, 4'hf, 4'h4);
    $fclose(fo);
    if (errors == 0) $display("PASS (5 boot scenarios)"); else $display("FAIL (%0d errors)", errors);
    $finish;
  end
endmodule
