// Self-checking testbench for lms_verify (vectors from gen_vectors.py, checked by lms_ref.py).
// Each vector: public key I and root, message, expected valid and err; the signature words are
// loaded from sig/sig<n>.hex into a memory served with a 3-cycle latency.
`timescale 1ns/1ps
module tb_lms_verify;
  reg clk = 0, rst = 1, start = 0;
  always #5 clk = ~clk;
  reg  [127:0] pk_i;
  reg  [255:0] pk_root, msg;
  wire         sig_req_valid;
  wire [9:0]   sig_req_addr;
  reg          sig_rsp_valid = 0;
  reg  [31:0]  sig_rsp_data = 0;
  wire         busy, done, valid;
  wire [2:0]   err;
  wire [15:0]  blocks;
  reg  [31:0]  sigmem [0:626];

  lms_verify dut (.clk(clk), .rst(rst), .start(start), .pk_i(pk_i), .pk_root(pk_root), .msg(msg),
    .sig_req_valid(sig_req_valid), .sig_req_ready(1'b1), .sig_req_addr(sig_req_addr),
    .sig_rsp_valid(sig_rsp_valid), .sig_rsp_data(sig_rsp_data),
    .busy(busy), .done(done), .valid(valid), .err(err), .blocks(blocks));

  // signature memory, 3-cycle latency
  reg [1:0] lat = 0; reg pend = 0; reg [9:0] a = 0;
  always @(posedge clk) begin
    sig_rsp_valid <= 1'b0;
    if (pend) begin
      if (lat == 0) begin sig_rsp_valid <= 1'b1; sig_rsp_data <= sigmem[a]; pend <= 1'b0; end
      else lat <= lat - 1;
    end else if (sig_req_valid) begin pend <= 1'b1; a <= sig_req_addr; lat <= 2; end
  end

  integer f, t, n, r, ev, ee, errors, cyc, c0, words;
  reg [8*64-1:0] fname;
  always @(posedge clk) cyc <= cyc + 1;
  initial begin
    errors = 0; cyc = 0; n = 0;
    f = $fopen("vectors.txt", "r");
    t = $fopen("trace.out", "w");
    repeat (4) @(posedge clk);
    @(negedge clk) rst = 0;
    while (!$feof(f)) begin
      r = $fscanf(f, "%h %h %h %d %d\n", pk_i, pk_root, msg, ev, ee);
      if (r == 5) begin
        $sformat(fname, "sig/sig%0d.hex", n);
        $readmemh(fname, sigmem);
        @(negedge clk) start = 1;
        c0 = cyc;
        @(negedge clk) start = 0;
        while (!done) @(negedge clk);
        $fdisplay(t, "%0d vec=%0d valid=%0d err=%0d blocks=%0d cycles=%0d", cyc, n, valid, err, blocks, cyc - c0);
        if (valid !== ev[0] || err !== ee[2:0]) begin
          errors = errors + 1;
          $display("vector %0d: got valid=%0d err=%0d, expected valid=%0d err=%0d", n, valid, err, ev, ee);
        end
        n = n + 1;
      end
    end
    $fclose(t);
    if (errors == 0 && n > 0) $display("PASS (%0d vectors)", n); else $display("FAIL (%0d errors)", errors);
    $finish;
  end
endmodule
