// boot_ctrl: power-on and boot sequencer of the Kubernetes computer.
//
// Steps (boot_step):
//   0 POWER    wait until pwr_good has been stable for PG_STABLE cycles
//   1 IO       release the I/O reset (console UART first, so every later step can report)
//   2 MEM      release the memory reset
//   3 BIST     March C- over the object-memory SRAM port; a fault halts with E_BIST
//   4 MEASURE  stream the firmware image and the desired-state bundle from NVM into SHA-256 and
//              compare the digest with the fused reference (OTP); no NVM -> "blank machine".
//              With SIG=1 the OTP holds an LMS public key (otp_pk_i, otp_ref = root T[1]) instead of
//              a digest, and the digest must carry a valid LMS signature (lms_verify, RFC 8554)
//   5 REPLAY   release the object store reset and hand it the object log to replay
//   6 CPU      release the CPU complex reset
//   7 SERVING  the machine serves the Kubernetes API
//   15 HALTED  boot stopped; boot_err holds the reason
//
// NVM image (32-bit words, bytes big-endian): word 0 magic "KSB1" (0x4B534231), word 1
// {firmware words, bundle words}, then the firmware words, then the bundle words, then the
// persisted object log, whose word address goes to the object store as ose_replay_base.
// With SIG=1 the 627-word LMS signature of the digest sits between the bundle and the object log.
// The measured message is firmware || bundle.

module boot_ctrl #(
  parameter PG_STABLE = 8,      // cycles of stable power-good
  parameter RST_GAP   = 4,      // cycles between reset releases
  parameter SRAM_AW   = 6,      // BIST address width
  parameter SRAM_DW   = 8,      // BIST data width
  parameter NVM_AW    = 16,     // NVM word address width
  parameter TO_NVM    = 64,     // NVM response timeout, cycles
  parameter TO_REPLAY = 1024,   // object log replay timeout, cycles
  parameter TMR_W     = 16,     // step timer width; must hold TO_REPLAY
  parameter SIG       = 0       // 1: verify an LMS signature instead of comparing with a fused digest
) (
  input  logic               clk,
  input  logic               rst,          // power-on reset from the always-on domain
  input  logic               pwr_good,     // asynchronous
  // reset outputs, active high, released in order
  output logic               rst_io,
  output logic               rst_mem,
  output logic               rst_ose,
  output logic               rst_cpu,
  // SRAM port for BIST (1-cycle read latency); bist_active = boot owns the port
  output logic               bist_active,
  output logic               sram_en,
  output logic               sram_we,
  output logic [SRAM_AW-1:0] sram_addr,
  output logic [SRAM_DW-1:0] sram_wdata,
  input  logic [SRAM_DW-1:0] sram_rdata,
  output logic [SRAM_AW-1:0] bist_fail_addr,
  // NVM read port
  input  logic               nvm_present,
  output logic               nvm_req_valid,
  input  logic               nvm_req_ready,
  output logic [NVM_AW-1:0]  nvm_req_addr,
  input  logic               nvm_rsp_valid,
  input  logic [31:0]        nvm_rsp_data,
  // fuses
  input  logic [255:0]       otp_ref,      // reference digest of firmware || bundle (SIG=1: LMS root T[1])
  /* verilator lint_off UNUSEDSIGNAL */
  input  logic [127:0]       otp_pk_i,     // SIG=1: LMS public key identifier I
  /* verilator lint_on UNUSEDSIGNAL */
  input  logic               otp_blank_ok, // allow a blank-machine boot without NVM
  // object store replay handshake
  output logic               ose_replay_req,
  output logic               ose_replay_blank,
  output logic [NVM_AW-1:0]  ose_replay_base,
  input  logic               ose_replay_done,
  input  logic               ose_replay_err,
  // status
  output logic [3:0]         boot_step,
  output logic [3:0]         boot_err,
  output logic               serving,
  output logic               halted,
  output logic [255:0]       meas_digest,
  output logic [2:0]         sig_err,      // SIG=1: lms_verify error code (0 none, 4 root mismatch)
  output logic [15:0]        sig_blocks,   // SIG=1: SHA-256 blocks spent on the signature
  // console byte stream (to the UART transmit FIFO)
  output logic               con_valid,
  input  logic               con_ready,
  output logic [7:0]         con_data
);
  // error codes
  localparam [3:0] E_NONE = 4'h0, E_BIST = 4'h1, E_NO_NVM = 4'h2, E_IMAGE = 4'h3,
                   E_NVM_TO = 4'h4, E_HASH = 4'h5, E_REPLAY = 4'h6, E_REPLAY_TO = 4'h7,
                   E_SIG = 4'h8;
  // messages
  localparam [3:0] M_HELLO = 4'd0, M_BIST_OK = 4'd1, M_BIST_FAIL = 4'd2, M_BLANK = 4'd3,
                   M_NO_NVM = 4'd4, M_IMAGE = 4'd5, M_NVM_TO = 4'd6, M_HASH_OK = 4'd7,
                   M_HASH_BAD = 4'd8, M_REPLAY_OK = 4'd9, M_REPLAY_BAD = 4'd10,
                   M_SERVING = 4'd11, M_HALT = 4'd12, M_SIG_OK = 4'd13,
                   M_SIG_BAD = 4'd14;
  // steps
  localparam [3:0] ST_POWER = 4'd0, ST_IO = 4'd1, ST_MEM = 4'd2, ST_BIST = 4'd3,
                   ST_MEASURE = 4'd4, ST_REPLAY = 4'd5, ST_CPU = 4'd6, ST_SERVING = 4'd7,
                   ST_HALTED = 4'd15;

  typedef enum logic [3:0] {
    B_PG, B_GAP, B_BIST, B_HDR0, B_HDR1, B_HASH, B_DIGEST, B_REPLAY, B_SAY, B_DONE, B_SIG
  } bstate_t;

  bstate_t     st, ret_st;
  logic [1:0]  pg_sync;
  logic [TMR_W-1:0] tmr;
  logic        brownout;      // power-good lost after it was seen: back to POWER, all resets on

  always_ff @(posedge clk) begin
    if (rst) pg_sync <= 2'b00;
    else     pg_sync <= {pg_sync[0], pwr_good};
  end
  assign brownout = (st != B_PG) && !pg_sync[1];

  // ---------------- console ----------------
  logic [3:0]  msg;
  logic [4:0]  msg_idx;
  logic [7:0]  msg_ch;
  logic        halt_after;

  function automatic [7:0] hexdig(input [3:0] v);
    hexdig = (v < 4'd10) ? (8'h30 + {4'd0, v}) : (8'h37 + {4'd0, v});
  endfunction

  logic [127:0] s;
  always_comb begin
    case (msg)
      4'd0:  s = 128'h4b5320424f4f540d0a00000000000000;  // "KS BOOT\r\n"
      4'd1:  s = 128'h42495354204f4b0d0a00000000000000;  // "BIST OK\r\n"
      4'd2:  s = 128'h42495354204641494c0d0a0000000000;  // "BIST FAIL\r\n"
      4'd3:  s = 128'h4e564d204e4f4e4520424c414e4b0d0a;  // "NVM NONE BLANK\r\n"
      4'd4:  s = 128'h4e564d204e4f4e450d0a000000000000;  // "NVM NONE\r\n"
      4'd5:  s = 128'h494d414745204241440d0a0000000000;  // "IMAGE BAD\r\n"
      4'd6:  s = 128'h4e564d2054494d454f55540d0a000000;  // "NVM TIMEOUT\r\n"
      4'd7:  s = 128'h48415348204f4b0d0a00000000000000;  // "HASH OK\r\n"
      4'd8:  s = 128'h48415348204241440d0a000000000000;  // "HASH BAD\r\n"
      4'd9:  s = 128'h5245504c4159204f4b0d0a0000000000;  // "REPLAY OK\r\n"
      4'd10: s = 128'h5245504c4159204641494c0d0a000000;  // "REPLAY FAIL\r\n"
      4'd11: s = 128'h53455256494e470d0a00000000000000;  // "SERVING\r\n"
      4'd13: s = 128'h534947204f4b0d0a0000000000000000;  // "SIG OK\r\n"
      4'd14: s = 128'h534947204241440d0a00000000000000;  // "SIG BAD\r\n"
      default: s = {48'h48414c542045, hexdig(boot_err), 16'h0d0a, 56'h0};  // "HALT E<n>\r\n"
    endcase
    msg_ch = 8'h00;
    for (int i = 0; i < 16; i++) if (msg_idx == 5'(i)) msg_ch = s[127 - 8*i -: 8];
  end
  assign con_data  = msg_ch;
  assign con_valid = (st == B_SAY) && (msg_ch != 8'h00);

  // ---------------- March C- BIST ----------------
  // Elements: 0 up(w0) 1 up(r0,w1) 2 up(r1,w0) 3 down(r0,w1) 4 down(r1,w0) 5 up(r0)
  logic [2:0]          m_el;
  logic [SRAM_AW-1:0]  m_addr;
  logic                m_ph;           // 0: read issued / write-only step, 1: check + write
  logic                m_rbit, m_wbit;
  logic                m_last_addr;
  always_comb begin
    case (m_el)
      3'd1, 3'd3: begin m_rbit = 1'b0; m_wbit = 1'b1; end
      3'd2, 3'd4: begin m_rbit = 1'b1; m_wbit = 1'b0; end
      default:    begin m_rbit = 1'b0; m_wbit = 1'b0; end
    endcase
    m_last_addr = (m_el == 3'd3 || m_el == 3'd4) ? (m_addr == '0) : (m_addr == '1);
  end
  assign sram_addr  = m_addr;
  assign sram_wdata = {SRAM_DW{m_wbit}};
  assign sram_en    = (st == B_BIST);
  assign sram_we    = (st == B_BIST) && (m_el == 3'd0 || (m_ph && m_el != 3'd5));

  // ---------------- measurement: SHA-256 with padding ----------------
  logic [15:0]  fw_words, bd_words;
  logic [16:0]  n_words;                // data words in the message
  logic [17:0]  p_words;                // words after padding
  logic [17:0]  widx;                   // next message word index
  logic [3:0]   bfill;                  // words in the block buffer
  logic [511:0] blk;
  logic         blk_full, first_blk, req_out;
  logic [31:0]  pad_word;
  logic         sha_valid, sha_ready, sha_dvalid;
  logic [255:0] sha_digest;

  assign n_words = {1'b0, fw_words} + {1'b0, bd_words};
  // one 0x80 word plus two length words, rounded up to whole 16-word blocks
  assign p_words = ({1'b0, n_words} + 18'd3 + 18'd15) & ~18'd15;
  // after the data: a 0x80000000 word, zeros, and the 64-bit length in bits (n_words * 32)
  always_comb begin
    if (widx == {1'b0, n_words})      pad_word = 32'h80000000;
    else if (widx == p_words - 18'd1) pad_word = {10'd0, n_words, 5'd0};
    else                              pad_word = 32'h0;
  end

  sha256_core u_sha (
    .clk(clk), .rst(rst), .in_valid(sha_valid), .in_ready(sha_ready), .in_first(first_blk),
    .in_block(blk), .digest(sha_digest), .digest_valid(sha_dvalid));
  assign sha_valid   = (st == B_HASH) && blk_full;
  assign meas_digest = sha_digest;

  // ---------------- signature check (SIG=1) ----------------
  logic        sig_start, sig_done, sig_valid, sig_rq, sig_rsp_pend;
  logic [9:0]  sig_addr;
  logic [NVM_AW-1:0] nvm_addr_q, sig_base;
  assign sig_base = NVM_AW'(32'd2 + {15'd0, n_words});
  generate if (SIG != 0) begin : g_sig
    /* verilator lint_off UNUSEDSIGNAL */
    logic        lms_busy;  // the sequencer waits on done; busy is for debug
    /* verilator lint_on UNUSEDSIGNAL */
    lms_verify u_lms (
      .clk(clk), .rst(rst || brownout), .start(sig_start), .pk_i(otp_pk_i), .pk_root(otp_ref),
      .msg(sha_digest), .sig_req_valid(sig_rq), .sig_req_ready(nvm_req_ready && st == B_SIG),
      .sig_req_addr(sig_addr), .sig_rsp_valid(nvm_rsp_valid && st == B_SIG), .sig_rsp_data(nvm_rsp_data),
      .busy(lms_busy), .done(sig_done), .valid(sig_valid), .err(sig_err), .blocks(sig_blocks));
  end else begin : g_nosig
    assign sig_rq = 1'b0; assign sig_addr = 10'd0; assign sig_done = 1'b0; assign sig_valid = 1'b0;
    assign sig_err = 3'd0; assign sig_blocks = 16'd0;
  end endgenerate

  assign nvm_req_valid = (st == B_SIG) ? sig_rq : req_out;
  assign nvm_req_addr  = (st == B_SIG) ? sig_base + NVM_AW'(sig_addr) : nvm_addr_q;
  assign bist_active   = (st == B_BIST);

  // ---------------- main sequencer ----------------
  always_ff @(posedge clk) begin
    if (rst || brownout) begin
      st <= B_PG; ret_st <= B_PG; tmr <= '0;
      rst_io <= 1'b1; rst_mem <= 1'b1; rst_ose <= 1'b1; rst_cpu <= 1'b1;
      boot_step <= ST_POWER; boot_err <= E_NONE; serving <= 1'b0; halted <= 1'b0;
      msg <= M_HELLO; msg_idx <= 5'd0; halt_after <= 1'b0;
      m_el <= 3'd0; m_addr <= '0; m_ph <= 1'b0; bist_fail_addr <= '0;
      fw_words <= 16'd0; bd_words <= 16'd0; widx <= 18'd0; bfill <= 4'd0; blk <= '0;
      blk_full <= 1'b0; first_blk <= 1'b1; req_out <= 1'b0; nvm_addr_q <= '0;
      ose_replay_req <= 1'b0; ose_replay_blank <= 1'b0; ose_replay_base <= '0;
      sig_start <= 1'b0; sig_rsp_pend <= 1'b0;
    end else begin
      tmr <= tmr + TMR_W'(1);
      sig_start <= 1'b0;
      case (st)
        // ---- power good, then reset releases ----
        B_PG: begin
          if (!pg_sync[1]) tmr <= '0;
          else if (tmr == TMR_W'(PG_STABLE - 1)) begin
            boot_step <= ST_IO; rst_io <= 1'b0; tmr <= '0; st <= B_GAP;
          end
        end
        B_GAP: if (tmr == TMR_W'(RST_GAP - 1)) begin
          tmr <= '0;
          if (boot_step == ST_IO) begin
            boot_step <= ST_MEM; rst_mem <= 1'b0;
            msg <= M_HELLO; msg_idx <= 5'd0; ret_st <= B_GAP; st <= B_SAY;
          end else if (boot_step == ST_MEM) begin
            boot_step <= ST_BIST; m_el <= 3'd0; m_addr <= '0; m_ph <= 1'b0; st <= B_BIST;
          end else if (boot_step == ST_REPLAY) begin
            ose_replay_req <= 1'b1; st <= B_REPLAY;
          end else begin
            boot_step <= ST_SERVING; serving <= 1'b1;
            msg <= M_SERVING; msg_idx <= 5'd0; ret_st <= B_DONE; st <= B_SAY;
          end
        end

        // ---- March C- ----
        B_BIST: begin
          if (m_ph && m_el != 3'd0 && sram_rdata != {SRAM_DW{m_rbit}}) begin
            bist_fail_addr <= m_addr; boot_err <= E_BIST; halt_after <= 1'b1;
            msg <= M_BIST_FAIL; msg_idx <= 5'd0; st <= B_SAY;
          end else if (m_el != 3'd0 && !m_ph) begin
            m_ph <= 1'b1;                              // read issued, check next cycle
          end else begin
            m_ph <= 1'b0;
            if (m_last_addr) begin
              if (m_el == 3'd5) begin
                boot_step <= ST_MEASURE; msg <= M_BIST_OK; msg_idx <= 5'd0;
                ret_st <= B_HDR0; st <= B_SAY; tmr <= '0;
              end else begin
                m_el   <= m_el + 3'd1;
                m_addr <= (m_el == 3'd2 || m_el == 3'd3) ? '1 : '0;
              end
            end else begin
              m_addr <= (m_el == 3'd3 || m_el == 3'd4) ? m_addr - 1'b1 : m_addr + 1'b1;
            end
          end
        end

        // ---- image header ----
        B_HDR0: begin
          if (!nvm_present) begin
            if (otp_blank_ok) begin
              ose_replay_blank <= 1'b1; ose_replay_base <= '0;
              boot_step <= ST_REPLAY; rst_ose <= 1'b0;
              msg <= M_BLANK; msg_idx <= 5'd0; ret_st <= B_GAP; st <= B_SAY; tmr <= '0;
            end else begin
              boot_err <= E_NO_NVM; halt_after <= 1'b1; msg <= M_NO_NVM; msg_idx <= 5'd0; st <= B_SAY;
            end
          end else begin
            if (!req_out && tmr == '0) begin req_out <= 1'b1; nvm_addr_q <= '0; end
            if (req_out && nvm_req_ready) req_out <= 1'b0;
            if (nvm_rsp_valid) begin
              tmr <= '0;
              if (nvm_addr_q == '0) begin
                if (nvm_rsp_data != 32'h4B534231) begin
                  boot_err <= E_IMAGE; halt_after <= 1'b1; msg <= M_IMAGE; msg_idx <= 5'd0; st <= B_SAY;
                end else begin
                  req_out <= 1'b1; nvm_addr_q <= NVM_AW'(1);
                end
              end else begin
                fw_words <= nvm_rsp_data[31:16]; bd_words <= nvm_rsp_data[15:0];
                widx <= 18'd0; bfill <= 4'd0; first_blk <= 1'b1; st <= B_HDR1;
              end
            end else if (tmr == TMR_W'(TO_NVM)) begin
              boot_err <= E_NVM_TO; halt_after <= 1'b1; msg <= M_NVM_TO; msg_idx <= 5'd0; st <= B_SAY;
            end
          end
        end
        // issue the first data read, if any
        B_HDR1: begin
          ose_replay_base <= NVM_AW'(32'd2 + {15'd0, n_words} + ((SIG != 0) ? 32'd627 : 32'd0));
          tmr <= '0;
          if (n_words != 17'd0) begin req_out <= 1'b1; nvm_addr_q <= NVM_AW'(2); end
          st <= B_HASH;
        end

        // ---- stream words into 512-bit blocks ----
        B_HASH: begin
          if (req_out && nvm_req_ready) req_out <= 1'b0;
          if (blk_full) begin
            if (sha_ready) begin                       // block accepted by the core this cycle
              blk_full  <= 1'b0;
              first_blk <= 1'b0;
              if (widx == p_words) st <= B_DIGEST;
              else if (widx < {1'b0, n_words}) begin
                req_out <= 1'b1; nvm_addr_q <= NVM_AW'(widx + 18'd2); tmr <= '0;
              end
            end
          end else if (widx < {1'b0, n_words}) begin
            if (nvm_rsp_valid) begin
              tmr   <= '0;
              blk   <= {blk[479:0], nvm_rsp_data};
              bfill <= bfill + 4'd1;
              widx  <= widx + 18'd1;
              if (bfill == 4'd15) blk_full <= 1'b1;
              else if (widx + 18'd1 < {1'b0, n_words}) begin
                req_out <= 1'b1; nvm_addr_q <= NVM_AW'(widx + 18'd3);
              end
            end else if (tmr == TMR_W'(TO_NVM)) begin
              boot_err <= E_NVM_TO; halt_after <= 1'b1; msg <= M_NVM_TO; msg_idx <= 5'd0; st <= B_SAY;
            end
          end else begin
            blk   <= {blk[479:0], pad_word};
            bfill <= bfill + 4'd1;
            widx  <= widx + 18'd1;
            if (bfill == 4'd15) blk_full <= 1'b1;
          end
        end
        B_DIGEST: if (sha_ready && sha_dvalid) begin
          if (SIG != 0) begin
            sig_start <= 1'b1; sig_rsp_pend <= 1'b0; tmr <= '0; st <= B_SIG;
          end else if (sha_digest == otp_ref) begin
            boot_step <= ST_REPLAY; rst_ose <= 1'b0; tmr <= '0;
            msg <= M_HASH_OK; msg_idx <= 5'd0; ret_st <= B_GAP; st <= B_SAY;
          end else begin
            boot_err <= E_HASH; halt_after <= 1'b1; msg <= M_HASH_BAD; msg_idx <= 5'd0; st <= B_SAY;
          end
        end

        // ---- LMS signature of the digest (SIG=1) ----
        B_SIG: begin
          if (sig_rq && nvm_req_ready) begin sig_rsp_pend <= 1'b1; tmr <= '0; end
          if (nvm_rsp_valid) sig_rsp_pend <= 1'b0;
          if (sig_done && !sig_start) begin
            if (sig_valid) begin
              boot_step <= ST_REPLAY; rst_ose <= 1'b0; tmr <= '0;
              msg <= M_SIG_OK; msg_idx <= 5'd0; ret_st <= B_GAP; st <= B_SAY;
            end else begin
              boot_err <= E_SIG; halt_after <= 1'b1; msg <= M_SIG_BAD; msg_idx <= 5'd0; st <= B_SAY;
            end
          end else if (sig_rsp_pend && tmr == TMR_W'(TO_NVM)) begin
            boot_err <= E_NVM_TO; halt_after <= 1'b1; msg <= M_NVM_TO; msg_idx <= 5'd0; st <= B_SAY;
          end
        end

        // ---- object log replay ----
        B_REPLAY: begin
          if (ose_replay_done || ose_replay_err || tmr == TMR_W'(TO_REPLAY)) ose_replay_req <= 1'b0;
          if (ose_replay_err) begin
            boot_err <= E_REPLAY; halt_after <= 1'b1; msg <= M_REPLAY_BAD; msg_idx <= 5'd0; st <= B_SAY;
          end else if (ose_replay_done) begin
            boot_step <= ST_CPU; rst_cpu <= 1'b0; tmr <= '0;
            msg <= M_REPLAY_OK; msg_idx <= 5'd0; ret_st <= B_GAP; st <= B_SAY;
          end else if (tmr == TMR_W'(TO_REPLAY)) begin
            boot_err <= E_REPLAY_TO; halt_after <= 1'b1; msg <= M_REPLAY_BAD; msg_idx <= 5'd0; st <= B_SAY;
          end
        end

        // ---- print a message, then continue or halt ----
        B_SAY: begin
          if (msg_ch == 8'h00 || msg_idx == 5'd16) begin
            msg_idx <= 5'd0;
            tmr     <= '0;
            if (halt_after && msg != M_HALT) begin
              msg <= M_HALT;
            end else if (halt_after) begin
              boot_step <= ST_HALTED; halted <= 1'b1; st <= B_DONE;
            end else st <= ret_st;
          end else if (con_ready) msg_idx <= msg_idx + 5'd1;
        end
        default: ;                                     // B_DONE: serving or halted
      endcase
    end
  end
endmodule
