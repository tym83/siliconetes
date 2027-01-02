// LMS signature verifier (RFC 8554) for LMS_SHA256_M32_H10 with LMOTS_SHA256_N32_W4.
//
// The root of trust fuses the public key (I, T[1]) into OTP. At boot the measured digest M of the
// firmware and the desired-state bundle is the signed message; the signature lies in NVM as 32-bit
// big-endian words:
//   word 0 q | 1 LMOTS type (3) | 2..9 C | 10 + 8i .. 17 + 8i y[i], i = 0..66 | 546 LMS type (6) |
//   547 + 8k .. 554 + 8k path[k], k = 0..9                                        (627 words)
// Hash-based signatures need nothing but SHA-256: two byte-stream SHA-256 engines do all the work.
// Engine A computes Q, the 67 Winternitz chains, the leaf and the path; engine B absorbs the chain
// ends z[i] into the candidate OTS public key Kc while engine A goes on with the next chain.
module lms_verify (
    input  logic         clk,
    input  logic         rst,
    input  logic         start,         // pulse: verify msg with the signature in NVM
    input  logic [127:0] pk_i,          // public key identifier I
    input  logic [255:0] pk_root,       // public key root T[1]
    input  logic [255:0] msg,           // signed message (the measured digest)
    // signature word port: one request outstanding, any latency
    output logic         sig_req_valid,
    input  logic         sig_req_ready,
    output logic [9:0]   sig_req_addr,
    input  logic         sig_rsp_valid,
    input  logic [31:0]  sig_rsp_data,
    output logic         busy,
    output logic         done,          // level until the next start
    output logic         valid,         // with done: the signature verifies
    output logic [2:0]   err,           // 0 none, 1 LMOTS type, 2 LMS type, 3 q out of range, 4 root mismatch
    output logic [15:0]  blocks         // SHA-256 blocks compressed (engines A and B)
);
  localparam logic [15:0] D_PBLC = 16'h8080, D_MESG = 16'h8181, D_LEAF = 16'h8282, D_INTR = 16'h8383;

  // ---------------------------------------------------------------- byte emitter
  typedef enum logic [2:0] {MT_Q, MT_CHAIN, MT_KCHEAD, MT_Z, MT_LEAF, MT_INTR} mtype_t;
  typedef enum logic [3:0] {SG_I, SG_QW, SG_R, SG_RH, SG_D, SG_U16I, SG_U8J, SG_C, SG_M, SG_TMP,
                            SG_KC, SG_PL, SG_PR, SG_END} seg_t;

  mtype_t mt;
  seg_t   seg;
  logic [5:0] bidx;        // byte index inside the segment
  logic   em_busy, em_tgt_b, em_last_ok;

  logic [31:0]  q, r;
  logic [255:0] c_reg, tmp, kc, pth;
  logic [15:0]  dconst;
  logic [6:0]   ci;        // chain index i, 0..66
  logic [3:0]   cj;        // chain step j
  logic [3:0]   lvl;       // path level k

  function automatic [5:0] seg_len(input seg_t s);
    case (s)
      SG_I: seg_len = 6'd16;
      SG_QW, SG_R, SG_RH: seg_len = 6'd4;
      SG_D, SG_U16I: seg_len = 6'd2;
      SG_U8J: seg_len = 6'd1;
      default: seg_len = 6'd32;
    endcase
  endfunction

  function automatic seg_t seg_next(input mtype_t m, input seg_t s);
    seg_next = SG_END;
    case (m)
      MT_Q:      case (s) SG_I: seg_next = SG_QW; SG_QW: seg_next = SG_D; SG_D: seg_next = SG_C;
                          SG_C: seg_next = SG_M; default: seg_next = SG_END; endcase
      MT_CHAIN:  case (s) SG_I: seg_next = SG_QW; SG_QW: seg_next = SG_U16I; SG_U16I: seg_next = SG_U8J;
                          SG_U8J: seg_next = SG_TMP; default: seg_next = SG_END; endcase
      MT_KCHEAD: case (s) SG_I: seg_next = SG_QW; SG_QW: seg_next = SG_D; default: seg_next = SG_END; endcase
      MT_Z:      seg_next = SG_END;
      MT_LEAF:   case (s) SG_I: seg_next = SG_R; SG_R: seg_next = SG_D; SG_D: seg_next = SG_KC;
                          default: seg_next = SG_END; endcase
      MT_INTR:   case (s) SG_I: seg_next = SG_RH; SG_RH: seg_next = SG_D; SG_D: seg_next = SG_PL;
                          SG_PL: seg_next = SG_PR; default: seg_next = SG_END; endcase
      default: seg_next = SG_END;
    endcase
  endfunction

  function automatic seg_t seg_first(input mtype_t m);
    seg_first = (m == MT_Z) ? SG_TMP : SG_I;
  endfunction

  logic [255:0] w256;
  logic [7:0]   ebyte;
  logic [15:0]  u16i;
  logic [31:0]  rh;
  assign u16i = {9'd0, ci};
  assign rh   = {1'b0, r[31:1]};
  always_comb begin
    case (seg)
      SG_C:   w256 = c_reg;
      SG_M:   w256 = msg;
      SG_KC:  w256 = kc;
      SG_PL:  w256 = r[0] ? pth : tmp;
      SG_PR:  w256 = r[0] ? tmp : pth;
      default: w256 = tmp;
    endcase
    case (seg)
      SG_I:    ebyte = pk_i[8'd127 - 8'(bidx) * 8'd8 -: 8];
      SG_QW:   ebyte = q[5'd31 - 5'(bidx[1:0]) * 5'd8 -: 8];
      SG_R:    ebyte = r[5'd31 - 5'(bidx[1:0]) * 5'd8 -: 8];
      SG_RH:   ebyte = rh[5'd31 - 5'(bidx[1:0]) * 5'd8 -: 8];
      SG_D:    ebyte = bidx[0] ? dconst[7:0] : dconst[15:8];
      SG_U16I: ebyte = bidx[0] ? u16i[7:0] : u16i[15:8];
      SG_U8J:  ebyte = {4'd0, cj};
      default: ebyte = w256[8'd255 - 8'(bidx) * 8'd8 -: 8];
    endcase
  end

  logic last_byte;
  assign last_byte = (bidx == seg_len(seg) - 6'd1) && (seg_next(mt, seg) == SG_END) && em_last_ok;

  // two engines
  logic         a_start, a_valid, a_ready, a_done, b_start, b_valid, b_ready, b_done;
  logic [255:0] a_dig, b_dig;
  logic         a_blk, b_blk;
  assign a_valid = em_busy && !em_tgt_b;
  assign b_valid = em_busy && em_tgt_b;

  sha256_stream u_a (.clk(clk), .rst(rst), .start(a_start), .b_valid(a_valid), .b_data(ebyte),
                     .b_last(last_byte), .b_ready(a_ready), .digest(a_dig), .done(a_done), .blk(a_blk));
  sha256_stream u_b (.clk(clk), .rst(rst), .start(b_start), .b_valid(b_valid), .b_data(ebyte),
                     .b_last(last_byte), .b_ready(b_ready), .digest(b_dig), .done(b_done), .blk(b_blk));

  logic em_step;
  assign em_step = em_busy && (em_tgt_b ? b_ready : a_ready);

  // ---------------------------------------------------------------- Winternitz coefficients
  // Q || Cksm(Q): 64 nibbles of Q, then the 16-bit checksum (sum of 15 - nibble, shifted left by 4)
  logic [255:0] qd;
  logic [9:0]   csum;
  always_comb begin
    csum = 10'd0;
    for (int n = 0; n < 64; n++) csum = csum + (10'd15 - {6'd0, qd[255 - 4 * n -: 4]});
  end
  // Cksm = csum << 4 as a 16-bit field; its first three nibbles are csum[11:8], csum[7:4], csum[3:0]
  logic [3:0] coef;
  always_comb begin
    if (ci < 7'd64) coef = qd[8'd255 - 8'(ci) * 8'd4 -: 4];
    else case (ci)
      7'd64: coef = {2'd0, csum[9:8]};
      7'd65: coef = csum[7:4];
      default: coef = csum[3:0];
    endcase
  end

  // ---------------------------------------------------------------- sequencer
  typedef enum logic [4:0] {
    V_IDLE, V_RD, V_RD_WAIT, V_CHECK, V_Q_EMIT, V_Q_WAIT, V_KCH_EMIT, V_Y_RD, V_CHAIN_TEST, V_CH_EMIT,
    V_CH_WAIT, V_Z_EMIT, V_KC_WAIT, V_LEAF_EMIT, V_LEAF_WAIT, V_P_RD, V_P_EMIT, V_P_WAIT, V_DONE
  } vstate_t;
  vstate_t vs, rd_ret;

  logic [9:0]  rd_addr;
  logic [3:0]  rd_n, rd_k;      // words to read, words read
  logic [31:0] ots_t, lms_t;
  logic        req_out;

  assign sig_req_valid = (vs == V_RD) && !req_out;
  assign sig_req_addr  = rd_addr + {6'd0, rd_k};
  assign busy = (vs != V_IDLE) && (vs != V_DONE);

  // emitter launch helper signals (registered in the FSM)
  always_ff @(posedge clk) begin
    if (rst) begin
      vs <= V_IDLE; rd_ret <= V_IDLE; done <= 1'b0; valid <= 1'b0; err <= 3'd0; blocks <= 16'd0;
      em_busy <= 1'b0; em_tgt_b <= 1'b0; em_last_ok <= 1'b0; mt <= MT_Q; seg <= SG_I; bidx <= 6'd0;
      a_start <= 1'b0; b_start <= 1'b0; req_out <= 1'b0; rd_addr <= 10'd0; rd_n <= 4'd0; rd_k <= 4'd0;
      q <= 32'd0; r <= 32'd0; c_reg <= '0; tmp <= '0; kc <= '0; pth <= '0; qd <= '0; dconst <= 16'd0;
      ci <= 7'd0; cj <= 4'd0; lvl <= 4'd0; ots_t <= 32'd0; lms_t <= 32'd0;
    end else begin
      a_start <= 1'b0;
      b_start <= 1'b0;
      // emitter: one byte per clock into the selected engine
      if (em_step) begin
        if (bidx == seg_len(seg) - 6'd1) begin
          bidx <= 6'd0;
          if (seg_next(mt, seg) == SG_END) em_busy <= 1'b0;
          else seg <= seg_next(mt, seg);
        end else bidx <= bidx + 6'd1;
      end
      // block counter: one per engine block accepted by a core
      blocks <= blocks + {15'd0, a_blk} + {15'd0, b_blk};

      if (start) begin
        vs <= V_RD; rd_addr <= 10'd0; rd_n <= 4'd2; rd_k <= 4'd0; rd_ret <= V_RD; req_out <= 1'b0;
        done <= 1'b0; valid <= 1'b0; err <= 3'd0; blocks <= 16'd0; em_busy <= 1'b0;
        ci <= 7'd0; lvl <= 4'd0;
      end else case (vs)
        // generic read of rd_n words starting at rd_addr into the destination chosen by rd_addr
        V_RD: if (sig_req_ready && !req_out) begin req_out <= 1'b1; vs <= V_RD_WAIT; end
        V_RD_WAIT: if (sig_rsp_valid) begin
          req_out <= 1'b0;
          if (rd_addr == 10'd0) begin
            if (rd_k == 4'd0) q <= sig_rsp_data; else ots_t <= sig_rsp_data;
          end else if (rd_addr == 10'd2) c_reg <= {c_reg[223:0], sig_rsp_data};
          else if (rd_addr == 10'd546) lms_t <= sig_rsp_data;
          else if (rd_addr >= 10'd547) pth <= {pth[223:0], sig_rsp_data};
          else tmp <= {tmp[223:0], sig_rsp_data};
          if (rd_k + 4'd1 == rd_n) begin
            rd_k <= 4'd0;
            // read chain: header (q, type) -> C -> LMS type -> check
            if (rd_addr == 10'd0) begin rd_addr <= 10'd2; rd_n <= 4'd8; vs <= V_RD; end
            else if (rd_addr == 10'd2) begin rd_addr <= 10'd546; rd_n <= 4'd1; vs <= V_RD; end
            else if (rd_addr == 10'd546) vs <= V_CHECK;
            else vs <= rd_ret;
          end else begin
            rd_k <= rd_k + 4'd1; vs <= V_RD;
          end
        end
        V_CHECK: begin
          if (ots_t != 32'd3) begin err <= 3'd1; vs <= V_DONE; end
          else if (lms_t != 32'd6) begin err <= 3'd2; vs <= V_DONE; end
          else if (q >= 32'd1024) begin err <= 3'd3; vs <= V_DONE; end
          else begin
            a_start <= 1'b1; mt <= MT_Q; seg <= SG_I; bidx <= 6'd0; dconst <= D_MESG;
            em_tgt_b <= 1'b0; em_last_ok <= 1'b1; em_busy <= 1'b1; vs <= V_Q_EMIT;
          end
        end
        V_Q_EMIT: if (!em_busy) vs <= V_Q_WAIT;
        V_Q_WAIT: if (a_done) begin
          qd <= a_dig;
          // engine B starts Kc = H(I || q || D_PBLC || z[0] .. z[66])
          b_start <= 1'b1; mt <= MT_KCHEAD; seg <= SG_I; bidx <= 6'd0; dconst <= D_PBLC;
          em_tgt_b <= 1'b1; em_last_ok <= 1'b0; em_busy <= 1'b1; vs <= V_KCH_EMIT;
        end
        V_KCH_EMIT: if (!em_busy) begin
          rd_addr <= 10'd10 + {ci, 3'b000}; rd_n <= 4'd8; rd_k <= 4'd0; rd_ret <= V_CHAIN_TEST; vs <= V_RD;
        end
        V_Y_RD: vs <= V_RD;  // unused, kept for state numbering
        V_CHAIN_TEST: begin
          cj <= coef;
          vs <= V_CH_EMIT;
          if (coef == 4'd15) begin
            mt <= MT_Z; seg <= SG_TMP; bidx <= 6'd0; em_tgt_b <= 1'b1;
            em_last_ok <= (ci == 7'd66); em_busy <= 1'b1; vs <= V_Z_EMIT;
          end else begin
            a_start <= 1'b1; mt <= MT_CHAIN; seg <= SG_I; bidx <= 6'd0; em_tgt_b <= 1'b0;
            em_last_ok <= 1'b1; em_busy <= 1'b1; vs <= V_CH_WAIT;
          end
        end
        V_CH_EMIT: vs <= V_CH_WAIT;  // unused, kept for state numbering
        V_CH_WAIT: if (!em_busy && a_done) begin
          tmp <= a_dig;
          if (cj == 4'd14) begin
            mt <= MT_Z; seg <= SG_TMP; bidx <= 6'd0; em_tgt_b <= 1'b1;
            em_last_ok <= (ci == 7'd66); em_busy <= 1'b1; vs <= V_Z_EMIT;
          end else begin
            cj <= cj + 4'd1;
            a_start <= 1'b1; mt <= MT_CHAIN; seg <= SG_I; bidx <= 6'd0; em_tgt_b <= 1'b0;
            em_last_ok <= 1'b1; em_busy <= 1'b1;
          end
        end
        V_Z_EMIT: if (!em_busy) begin
          if (ci == 7'd66) vs <= V_KC_WAIT;
          else begin
            ci <= ci + 7'd1;
            rd_addr <= 10'd10 + {ci + 7'd1, 3'b000}; rd_n <= 4'd8; rd_k <= 4'd0; rd_ret <= V_CHAIN_TEST;
            vs <= V_RD;
          end
        end
        V_KC_WAIT: if (b_done) begin
          kc <= b_dig; r <= 32'd1024 + q;
          a_start <= 1'b1; mt <= MT_LEAF; seg <= SG_I; bidx <= 6'd0; dconst <= D_LEAF;
          em_tgt_b <= 1'b0; em_last_ok <= 1'b1; em_busy <= 1'b1; vs <= V_LEAF_WAIT;
        end
        V_LEAF_EMIT: vs <= V_LEAF_WAIT;  // unused
        V_LEAF_WAIT: if (!em_busy && a_done) begin
          tmp <= a_dig; lvl <= 4'd0;
          rd_addr <= 10'd547; rd_n <= 4'd8; rd_k <= 4'd0; rd_ret <= V_P_EMIT; vs <= V_RD;
        end
        V_P_EMIT: begin
          a_start <= 1'b1; mt <= MT_INTR; seg <= SG_I; bidx <= 6'd0; dconst <= D_INTR;
          em_tgt_b <= 1'b0; em_last_ok <= 1'b1; em_busy <= 1'b1; vs <= V_P_WAIT;
        end
        V_P_WAIT: if (!em_busy && a_done) begin
          tmp <= a_dig; r <= {1'b0, r[31:1]};
          if (lvl == 4'd9) vs <= V_DONE;
          else begin
            lvl <= lvl + 4'd1;
            rd_addr <= 10'd547 + {2'd0, lvl + 4'd1, 3'b000}; rd_n <= 4'd8; rd_k <= 4'd0; rd_ret <= V_P_EMIT;
            vs <= V_RD;
          end
        end
        V_DONE: begin
          if (!done) begin
            done  <= 1'b1;
            valid <= (err == 3'd0) && (tmp == pk_root);
            if (err == 3'd0 && tmp != pk_root) err <= 3'd4;
          end
        end
        default: vs <= V_IDLE;
      endcase
    end
  end
endmodule
