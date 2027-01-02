// ose_top — Object Store Engine of the Kubernetes computer.
//
// The engine keeps the cluster state the way etcd does for kube-apiserver: a flat key space,
// a single 64-bit revision counter (resourceVersion), a multi-version log of every change,
// optimistic concurrency by comparing the mod revision, watch fan-out to subscribers and
// compaction of superseded versions. All state lives in an external word-addressed memory
// (on-chip SRAM for the index, DRAM for the log); the engine itself is pure control logic.
//
// Memory regions (word = 64 bit, bases are CSR inputs):
//   HT    hash buckets:  [63] valid [62] tomb [61:32] tag [31:0] dir index
//   DIR   2 words/key:   w0 = {bucket[31:0], key_len[15:0], flags[15:0]} (flags[0] live)
//                        w1 = head slot
//   KEYS  KEYW words/key, zero padded
//   SLOT  8 words/slot:  w0 rev, w1 create_rev, w2 {prev_slot, dir}, w3 lease,
//                        w4 value pointer, w5 {value_len[31:0], flags[31:0]}
//                        (flags[0] tombstone, flags[1] created by this revision)
//   RING  1 word/rev:    slot of revision r at index r & ring_mask
//   SUBS  (1+KEYW) words/subscription: w0 = {active[63], exact[62], prefix_len[15:0]}, prefix
//   CMDK  KEYW words: key or prefix of the current command, written by host DMA, zero padded
//   SFREE, DFREE free stacks of slot and directory indices
module ose_top #(
    parameter int NSUB = 8,
    parameter int KEYW = 8
) (
    input  logic        clk,
    input  logic        rst,
    // CSR: memory map
    input  logic [31:0] base_ht,
    input  logic [31:0] ht_mask,
    input  logic [31:0] base_dir,
    input  logic [31:0] base_keys,
    input  logic [31:0] max_dir,
    input  logic [31:0] base_slot,
    input  logic [31:0] max_slot,
    input  logic [31:0] base_ring,
    input  logic [31:0] ring_mask,
    input  logic [31:0] base_subs,
    input  logic [31:0] base_cmdk,
    input  logic [31:0] base_sfree,
    input  logic [31:0] base_dfree,
    // command
    input  logic        cmd_valid,
    output logic        cmd_ready,
    input  logic [3:0]  cmd_op,
    input  logic [15:0] cmd_len,      // key or prefix length in bytes
    input  logic [63:0] cmd_rev,      // expected / read / compact / replay / start revision
    input  logic [63:0] cmd_vptr,
    input  logic [31:0] cmd_vlen,
    input  logic [63:0] cmd_lease,
    input  logic [31:0] cmd_arg,      // subscription index, replay kind, scan/hist flags
    input  logic [63:0] cmd_rev2,     // end revision for HIST
    // response stream
    output logic        resp_valid,
    input  logic        resp_ready,
    output logic [3:0]  resp_status,
    output logic        resp_last,
    output logic [63:0] resp_rev,     // global revision counter after the command
    output logic [31:0] resp_slot,
    output logic [31:0] resp_dir,
    output logic [63:0] rec_rev,
    output logic [63:0] rec_crev,
    output logic [31:0] rec_prev,
    output logic [63:0] rec_lease,
    output logic [63:0] rec_vptr,
    output logic [31:0] rec_vlen,
    output logic [31:0] rec_flags,
    output logic [31:0] resp_count,
    // commit stream (NVM journal + watch delivery)
    output logic        ev_valid,
    input  logic        ev_ready,
    output logic [63:0] ev_rev,
    output logic [31:0] ev_slot,
    output logic [NSUB-1:0] ev_match,
    // status registers
    output logic [63:0] cur_rev,
    output logic [63:0] compact_rev,
    output logic [31:0] slots_used,
    output logic [31:0] keys_used,
    // memory port: one outstanding request, completed by mem_ack
    output logic        mem_req,
    output logic        mem_we,
    output logic [31:0] mem_addr,
    output logic [63:0] mem_wdata,
    input  logic        mem_ack,
    input  logic [63:0] mem_rdata
);

  localparam logic [3:0] OP_NOP = 4'd0, OP_GET = 4'd1, OP_CREATE = 4'd2, OP_UPDATE = 4'd3,
                         OP_DELETE = 4'd4, OP_SCAN = 4'd5, OP_HIST = 4'd6, OP_SUB = 4'd7,
                         OP_COMPACT = 4'd8, OP_REPLAY = 4'd9;
  localparam logic [3:0] ST_OK = 4'd0, ST_NOTFOUND = 4'd1, ST_EXISTS = 4'd2, ST_MISMATCH = 4'd3,
                         ST_FULL = 4'd4, ST_RINGFULL = 4'd5, ST_BADCMD = 4'd6, ST_COMPACTED = 4'd7;
  localparam logic [31:0] NULL_SLOT = 32'hFFFF_FFFF;
  localparam logic [1:0] RK_CREATE = 2'd0, RK_UPDATE = 2'd1;
  localparam int SUBW = (NSUB > 1) ? $clog2(NSUB) : 1;

  typedef enum logic [6:0] {
    S_IDLE, S_DISPATCH,
    S_HASH_RD, S_HASH_MIX, S_PROBE_START, S_PROBE_RD, S_PROBE_DIR, S_PROBE_LEN, S_PROBE_KEY_A,
    S_PROBE_KEY_B, S_PROBE_NEXT, S_HEAD_RD, S_LOOKUP_DONE,
    S_RS_W0, S_RS_W1, S_RS_W2, S_RS_W3, S_RS_W4, S_RS_W5,
    S_GET_CHECK, S_CREATE_CHECK, S_UPDATE_CHECK, S_DELETE_CHECK, S_REPLAY_CHECK,
    S_DIR_ALLOC, S_DIR_POP, S_HT_WR, S_DIRW0_WR, S_KEYCOPY_RD, S_KEYCOPY_WR,
    S_COMMIT, S_SLOT_POP, S_SW0, S_SW1, S_SW2, S_SW3, S_SW4, S_SW5, S_HEAD_WR, S_RING_WR,
    S_FO_SUB, S_FO_CMP_A, S_FO_CMP_B, S_FO_NEXT, S_FO_EMIT,
    S_SCAN_DIR, S_SCAN_CMP_A, S_SCAN_CMP_B, S_SCAN_HEAD, S_SCAN_CHECK, S_SCAN_EMIT, S_SCAN_NEXT,
    S_HIST_RING, S_HIST_DIRW0, S_HIST_CMP_A, S_HIST_CMP_B, S_HIST_EMIT, S_HIST_NEXT,
    S_SUB_W0, S_SUB_RD, S_SUB_WR,
    S_CP_RING, S_CP_HEAD, S_CP_WALK_W0, S_CP_WALK_W2, S_CP_DECIDE, S_CP_FREE_SLOT,
    S_CP_DIR_RD, S_CP_HT_TOMB, S_CP_DIR_KILL, S_CP_FREE_DIR, S_CP_EMIT, S_CP_NEXT,
    S_RESP, S_RESP_WAIT
  } state_t;

  state_t st, rs_ret, after_resp;

  logic [3:0]  op;
  logic [15:0] klen, kwords;
  logic [63:0] arg_rev, arg_rev2, arg_lease, arg_vptr;
  logic [31:0] arg_vlen, arg_arg;
  logic [63:0] rev_q, floor_q;
  logic [63:0] occ_q;   // ring occupancy rev_q - floor_q, kept incrementally (off the commit path)
  logic [31:0] slot_top, dir_top, sfree_top, dfree_top;
  logic [63:0] h, wtmp;
  logic [15:0] wi;
  logic [31:0] bucket, free_bucket, cand_dir;
  logic        have_free, found;
  logic [31:0] dir_idx, head_slot, cur_slot, new_slot;
  logic [63:0] s_rev, s_crev, s_lease, s_vptr;
  logic [31:0] s_prev, s_dir, s_vlen, s_flags;
  logic [63:0] c_crev;
  logic [31:0] c_prev, c_flags;
  logic [31:0] sub_i;
  // active-lane register: the fan-out visits only lanes with a subscription
  logic [NSUB-1:0] sub_act;
  logic [31:0] fo_first, fo_next;

  // index of the lowest active lane at or above `from`, NSUB if there is none (priority encoder)
  function automatic [31:0] next_active(input logic [NSUB-1:0] act, input logic [31:0] from);
    logic hit;
    next_active = NSUB;
    hit = 1'b0;
    for (int i = 0; i < NSUB; i++) begin
      if (!hit && act[i] && 32'(i) >= from) begin
        next_active = 32'(i);
        hit = 1'b1;
      end
    end
  endfunction

  assign fo_first = next_active(sub_act, 32'd0);
  assign fo_next  = next_active(sub_act, sub_i + 32'd1);
  logic [15:0] sub_len;
  logic [NSUB-1:0] match_q;
  logic [31:0] iter_dir;
  logic [63:0] iter_rev;
  logic [31:0] count_q;
  logic [3:0]  r_status;
  logic        r_last;
  logic [31:0] cp_slot, cp_walk, cp_bucket;

  /* verilator lint_off UNUSEDSIGNAL */
  function automatic logic [63:0] hash_mix(input logic [63:0] hv, input logic [63:0] w);
    logic [63:0] x;
    x = {hv[58:0], hv[63:59]} ^ w;
    x = x + 64'h9E37_79B9_7F4A_7C15;
    x = x ^ {17'd0, x[63:17]};
    hash_mix = x;
  endfunction

  // bytes of word idx that belong to a prefix of plen bytes (little-endian byte order)
  function automatic logic [63:0] byte_mask(input logic [15:0] plen, input logic [15:0] idx);
    logic [15:0] rem;
    logic [63:0] m;
    rem = plen - {idx[12:0], 3'b000};
    if (rem >= 16'd8) m = {64{1'b1}};
    else m = ~({64{1'b1}} << {rem[2:0], 3'b000});
    byte_mask = m;
  endfunction

  function automatic logic [15:0] words_of(input logic [15:0] nbytes);
    logic [15:0] t;
    t = nbytes + 16'd7;
    words_of = {3'd0, t[15:3]};
  endfunction

  function automatic logic [31:0] keys_addr(input logic [31:0] d, input logic [15:0] i);
    keys_addr = base_keys + d * KEYW + {16'd0, i};
  endfunction
  function automatic logic [31:0] slot_addr(input logic [31:0] s, input logic [2:0] w);
    slot_addr = base_slot + {s[28:0], 3'b000} + {29'd0, w};
  endfunction
  function automatic logic [31:0] sub_addr(input logic [31:0] i, input logic [15:0] w);
    sub_addr = base_subs + i * (KEYW + 1) + {16'd0, w};
  endfunction
  function automatic logic [31:0] dir_addr(input logic [31:0] d, input logic w);
    dir_addr = base_dir + {d[30:0], w};
  endfunction

  /* verilator lint_on UNUSEDSIGNAL */

  assign cmd_ready   = (st == S_IDLE);
  assign cur_rev     = rev_q;
  assign compact_rev = floor_q;
  assign slots_used  = slot_top - sfree_top;
  assign keys_used   = dir_top - dfree_top;

  // a state advances when its memory access completes
  logic step;
  assign step = mem_req && mem_ack;

  // the memory access wanted by the current state
  logic        m_want, m_we;
  logic [31:0] m_addr;
  logic [63:0] m_wdata;

  always_comb begin
    m_want = 1'b0; m_we = 1'b0; m_addr = 32'd0; m_wdata = 64'd0;
    case (st)
      S_HASH_RD, S_PROBE_KEY_A, S_KEYCOPY_RD, S_FO_CMP_B, S_SCAN_CMP_A, S_HIST_CMP_A, S_SUB_RD:
        begin m_want = 1'b1; m_addr = base_cmdk + {16'd0, wi}; end
      S_PROBE_RD:     begin m_want = 1'b1; m_addr = base_ht + bucket; end
      S_PROBE_LEN:    begin m_want = 1'b1; m_addr = dir_addr(cand_dir, 1'b0); end
      S_PROBE_KEY_B:  begin m_want = 1'b1; m_addr = keys_addr(cand_dir, wi); end
      S_HEAD_RD:      begin m_want = 1'b1; m_addr = dir_addr(dir_idx, 1'b1); end
      S_RS_W0:        begin m_want = 1'b1; m_addr = slot_addr(cur_slot, 3'd0); end
      S_RS_W1:        begin m_want = 1'b1; m_addr = slot_addr(cur_slot, 3'd1); end
      S_RS_W2:        begin m_want = 1'b1; m_addr = slot_addr(cur_slot, 3'd2); end
      S_RS_W3:        begin m_want = 1'b1; m_addr = slot_addr(cur_slot, 3'd3); end
      S_RS_W4:        begin m_want = 1'b1; m_addr = slot_addr(cur_slot, 3'd4); end
      S_RS_W5:        begin m_want = 1'b1; m_addr = slot_addr(cur_slot, 3'd5); end
      S_DIR_POP:      begin m_want = 1'b1; m_addr = base_dfree + dfree_top; end
      S_HT_WR:        begin m_want = 1'b1; m_we = 1'b1; m_addr = base_ht + free_bucket;
                            m_wdata = {1'b1, 1'b0, h[63:34], dir_idx}; end
      S_DIRW0_WR:     begin m_want = 1'b1; m_we = 1'b1; m_addr = dir_addr(dir_idx, 1'b0);
                            m_wdata = {free_bucket, klen, 16'h0001}; end
      S_KEYCOPY_WR:   begin m_want = 1'b1; m_we = 1'b1; m_addr = keys_addr(dir_idx, wi); m_wdata = wtmp; end
      S_SLOT_POP:     begin m_want = 1'b1; m_addr = base_sfree + sfree_top; end
      S_SW0:          begin m_want = 1'b1; m_we = 1'b1; m_addr = slot_addr(new_slot, 3'd0); m_wdata = rev_q + 64'd1; end
      S_SW1:          begin m_want = 1'b1; m_we = 1'b1; m_addr = slot_addr(new_slot, 3'd1); m_wdata = c_crev; end
      S_SW2:          begin m_want = 1'b1; m_we = 1'b1; m_addr = slot_addr(new_slot, 3'd2); m_wdata = {c_prev, dir_idx}; end
      S_SW3:          begin m_want = 1'b1; m_we = 1'b1; m_addr = slot_addr(new_slot, 3'd3); m_wdata = arg_lease; end
      S_SW4:          begin m_want = 1'b1; m_we = 1'b1; m_addr = slot_addr(new_slot, 3'd4); m_wdata = arg_vptr; end
      S_SW5:          begin m_want = 1'b1; m_we = 1'b1; m_addr = slot_addr(new_slot, 3'd5); m_wdata = {arg_vlen, c_flags}; end
      S_HEAD_WR:      begin m_want = 1'b1; m_we = 1'b1; m_addr = dir_addr(dir_idx, 1'b1); m_wdata = {32'd0, new_slot}; end
      S_RING_WR:      begin m_want = 1'b1; m_we = 1'b1; m_addr = base_ring + (rev_q[31:0] & ring_mask); m_wdata = {32'd0, new_slot}; end
      S_FO_SUB:       begin m_want = (sub_i < NSUB); m_addr = sub_addr(sub_i, 16'd0); end
      S_FO_CMP_A:     begin m_want = 1'b1; m_addr = sub_addr(sub_i, wi + 16'd1); end
      S_SCAN_DIR:     begin m_want = (iter_dir < dir_top); m_addr = dir_addr(iter_dir, 1'b0); end
      S_SCAN_CMP_B:   begin m_want = 1'b1; m_addr = keys_addr(iter_dir, wi); end
      S_SCAN_HEAD:    begin m_want = 1'b1; m_addr = dir_addr(iter_dir, 1'b1); end
      S_HIST_RING:    begin m_want = !(iter_rev > arg_rev2 || iter_rev > rev_q);
                            m_addr = base_ring + (iter_rev[31:0] & ring_mask); end
      S_HIST_DIRW0:   begin m_want = 1'b1; m_addr = dir_addr(s_dir, 1'b0); end
      S_HIST_CMP_B:   begin m_want = 1'b1; m_addr = keys_addr(s_dir, wi); end
      S_SUB_W0:       begin m_want = 1'b1; m_we = 1'b1; m_addr = sub_addr(arg_arg, 16'd0);
                            m_wdata = {arg_rev[0], arg_rev[1], 46'd0, klen}; end
      S_SUB_WR:       begin m_want = 1'b1; m_we = 1'b1; m_addr = sub_addr(arg_arg, wi + 16'd1); m_wdata = wtmp; end
      S_CP_RING:      begin m_want = !(iter_rev > arg_rev || iter_rev > rev_q);
                            m_addr = base_ring + (iter_rev[31:0] & ring_mask); end
      S_CP_HEAD:      begin m_want = 1'b1; m_addr = dir_addr(s_dir, 1'b1); end
      S_CP_WALK_W0:   begin m_want = 1'b1; m_addr = slot_addr(cp_walk, 3'd0); end
      S_CP_WALK_W2:   begin m_want = 1'b1; m_addr = slot_addr(cp_walk, 3'd2); end
      S_CP_FREE_SLOT: begin m_want = 1'b1; m_we = 1'b1; m_addr = base_sfree + sfree_top; m_wdata = {32'd0, cp_slot}; end
      S_CP_DIR_RD:    begin m_want = 1'b1; m_addr = dir_addr(dir_idx, 1'b0); end
      S_CP_HT_TOMB:   begin m_want = 1'b1; m_we = 1'b1; m_addr = base_ht + cp_bucket; m_wdata = {2'b01, 62'd0}; end
      S_CP_DIR_KILL:  begin m_want = 1'b1; m_we = 1'b1; m_addr = dir_addr(dir_idx, 1'b0); m_wdata = 64'd0; end
      S_CP_FREE_DIR:  begin m_want = 1'b1; m_we = 1'b1; m_addr = base_dfree + dfree_top; m_wdata = {32'd0, dir_idx}; end
      default: ;
    endcase
  end

  always_ff @(posedge clk) begin
    if (rst) begin
      st <= S_IDLE; rs_ret <= S_IDLE; after_resp <= S_IDLE;
      mem_req <= 1'b0; mem_we <= 1'b0; mem_addr <= 32'd0; mem_wdata <= 64'd0;
      rev_q <= 64'd0; floor_q <= 64'd0; occ_q <= 64'd0;
      slot_top <= 32'd0; dir_top <= 32'd0; sfree_top <= 32'd0; dfree_top <= 32'd0;
      resp_valid <= 1'b0; ev_valid <= 1'b0; ev_rev <= 64'd0; ev_slot <= 32'd0; ev_match <= '0;
      match_q <= '0;
      op <= OP_NOP; klen <= 16'd0; kwords <= 16'd0;
      arg_rev <= 64'd0; arg_rev2 <= 64'd0; arg_lease <= 64'd0; arg_vptr <= 64'd0;
      arg_vlen <= 32'd0; arg_arg <= 32'd0;
      h <= 64'd0; wtmp <= 64'd0; wi <= 16'd0;
      bucket <= 32'd0; free_bucket <= 32'd0; cand_dir <= 32'd0; have_free <= 1'b0; found <= 1'b0;
      dir_idx <= 32'd0; head_slot <= NULL_SLOT; cur_slot <= NULL_SLOT; new_slot <= NULL_SLOT;
      s_rev <= 64'd0; s_crev <= 64'd0; s_lease <= 64'd0; s_vptr <= 64'd0;
      s_prev <= NULL_SLOT; s_dir <= 32'd0; s_vlen <= 32'd0; s_flags <= 32'd0;
      c_crev <= 64'd0; c_prev <= NULL_SLOT; c_flags <= 32'd0;
      sub_i <= 32'd0; sub_len <= 16'd0; sub_act <= '0;
      iter_dir <= 32'd0; iter_rev <= 64'd0; count_q <= 32'd0;
      r_status <= ST_OK; r_last <= 1'b1;
      cp_slot <= 32'd0; cp_walk <= 32'd0; cp_bucket <= 32'd0;
      resp_status <= 4'd0; resp_last <= 1'b0; resp_rev <= 64'd0; resp_slot <= 32'd0;
      resp_dir <= 32'd0; rec_rev <= 64'd0; rec_crev <= 64'd0; rec_prev <= 32'd0;
      rec_lease <= 64'd0; rec_vptr <= 64'd0; rec_vlen <= 32'd0; rec_flags <= 32'd0;
      resp_count <= 32'd0;
    end else begin
      if (ev_valid && ev_ready) ev_valid <= 1'b0;

      // memory handshake: raise the request of the current state, drop it on ack
      if (mem_req) begin
        if (mem_ack) mem_req <= 1'b0;
      end else if (m_want) begin
        mem_req <= 1'b1; mem_we <= m_we; mem_addr <= m_addr; mem_wdata <= m_wdata;
      end

      case (st)
        S_IDLE: begin
          if (cmd_valid) begin
            op <= cmd_op; klen <= cmd_len; kwords <= words_of(cmd_len);
            arg_rev <= cmd_rev; arg_rev2 <= cmd_rev2; arg_vptr <= cmd_vptr;
            arg_vlen <= cmd_vlen; arg_lease <= cmd_lease; arg_arg <= cmd_arg;
            count_q <= 32'd0;
            st <= S_DISPATCH;
          end
        end

        S_DISPATCH: begin
          h <= 64'hCBF2_9CE4_8422_2325;
          wi <= 16'd0; have_free <= 1'b0; found <= 1'b0;
          case (op)
            OP_GET, OP_REPLAY: st <= S_HASH_RD;
            // a change is admitted only if the revision ring and the slot pool can take it, so a
            // refused change leaves no trace (no directory entry for a CREATE that did not commit)
            OP_CREATE, OP_UPDATE, OP_DELETE: begin
              if (occ_q >= {32'd0, ring_mask}) begin
                r_status <= ST_RINGFULL; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
              end else if (sfree_top == 32'd0 && slot_top >= max_slot) begin
                r_status <= ST_FULL; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
              end else st <= S_HASH_RD;
            end
            OP_SCAN: begin iter_dir <= 32'd0; st <= S_SCAN_DIR; end
            OP_HIST: begin
              if (floor_q != 64'd0 && arg_rev <= floor_q) begin
                r_status <= ST_COMPACTED; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
              end else begin
                iter_rev <= arg_rev; st <= S_HIST_RING;
              end
            end
            OP_SUB: st <= S_SUB_W0;
            OP_COMPACT: begin iter_rev <= floor_q + 64'd1; st <= S_CP_RING; end
            default: begin
              r_status <= (op == OP_NOP) ? ST_OK : ST_BADCMD;
              r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
            end
          endcase
        end

        // hash unit
        S_HASH_RD: if (step) begin wtmp <= mem_rdata; st <= S_HASH_MIX; end
        S_HASH_MIX: begin
          h <= hash_mix(h, wtmp);
          if (wi + 16'd1 >= kwords) st <= S_PROBE_START;
          else begin wi <= wi + 16'd1; st <= S_HASH_RD; end
        end
        S_PROBE_START: begin
          bucket <= (h[31:0] ^ h[63:32]) & ht_mask;
          st <= S_PROBE_RD;
        end

        // linear probing
        S_PROBE_RD: if (step) begin wtmp <= mem_rdata; st <= S_PROBE_DIR; end
        S_PROBE_DIR: begin
          if (!wtmp[63]) begin
            if (!have_free) begin have_free <= 1'b1; free_bucket <= bucket; end
            if (!wtmp[62]) begin found <= 1'b0; st <= S_LOOKUP_DONE; end
            else st <= S_PROBE_NEXT;
          end else if (wtmp[61:32] != h[63:34]) begin
            st <= S_PROBE_NEXT;
          end else begin
            cand_dir <= wtmp[31:0];
            st <= S_PROBE_LEN;
          end
        end
        S_PROBE_LEN: if (step) begin
          if (mem_rdata[31:16] == klen) begin wi <= 16'd0; st <= S_PROBE_KEY_A; end
          else st <= S_PROBE_NEXT;
        end
        S_PROBE_KEY_A: if (step) begin wtmp <= mem_rdata; st <= S_PROBE_KEY_B; end
        S_PROBE_KEY_B: if (step) begin
          if (mem_rdata != wtmp) st <= S_PROBE_NEXT;
          else if (wi + 16'd1 >= kwords) begin found <= 1'b1; dir_idx <= cand_dir; st <= S_HEAD_RD; end
          else begin wi <= wi + 16'd1; st <= S_PROBE_KEY_A; end
        end
        S_PROBE_NEXT: begin
          bucket <= (bucket + 32'd1) & ht_mask;
          st <= S_PROBE_RD;
        end
        S_HEAD_RD: if (step) begin head_slot <= mem_rdata[31:0]; st <= S_LOOKUP_DONE; end

        S_LOOKUP_DONE: begin
          if (!found) begin
            if (op == OP_CREATE || op == OP_REPLAY) begin
              c_prev  <= NULL_SLOT;
              c_flags <= (op == OP_REPLAY && arg_arg[1:0] != RK_CREATE && arg_arg[1:0] != RK_UPDATE)
                         ? 32'd1 : 32'd2;
              st <= S_DIR_ALLOC;
            end else begin
              r_status <= ST_NOTFOUND; r_last <= 1'b1; after_resp <= S_IDLE;
              s_rev <= 64'd0; s_crev <= 64'd0; s_lease <= 64'd0; s_vptr <= 64'd0;
              s_vlen <= 32'd0; s_flags <= 32'd0; s_prev <= NULL_SLOT; cur_slot <= NULL_SLOT;
              st <= S_RESP;
            end
          end else begin
            cur_slot <= head_slot;
            case (op)
              OP_GET:    rs_ret <= S_GET_CHECK;
              OP_CREATE: rs_ret <= S_CREATE_CHECK;
              OP_UPDATE: rs_ret <= S_UPDATE_CHECK;
              OP_DELETE: rs_ret <= S_DELETE_CHECK;
              default:   rs_ret <= S_REPLAY_CHECK;
            endcase
            st <= S_RS_W0;
          end
        end

        // slot reader
        S_RS_W0: if (step) begin s_rev <= mem_rdata; st <= S_RS_W1; end
        S_RS_W1: if (step) begin s_crev <= mem_rdata; st <= S_RS_W2; end
        S_RS_W2: if (step) begin s_prev <= mem_rdata[63:32]; s_dir <= mem_rdata[31:0]; st <= S_RS_W3; end
        S_RS_W3: if (step) begin s_lease <= mem_rdata; st <= S_RS_W4; end
        S_RS_W4: if (step) begin s_vptr <= mem_rdata; st <= S_RS_W5; end
        S_RS_W5: if (step) begin s_vlen <= mem_rdata[63:32]; s_flags <= mem_rdata[31:0]; st <= rs_ret; end

        // GET: walk the version chain back to the requested revision
        S_GET_CHECK: begin
          if (arg_rev == 64'd0 || s_rev <= arg_rev) begin
            r_status <= s_flags[0] ? ST_NOTFOUND : ST_OK;
            r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else if (s_prev == NULL_SLOT) begin
            r_status <= ST_NOTFOUND; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else begin
            cur_slot <= s_prev; rs_ret <= S_GET_CHECK; st <= S_RS_W0;
          end
        end

        // compare-and-commit decisions
        S_CREATE_CHECK: begin
          if (!s_flags[0]) begin
            r_status <= ST_EXISTS; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else begin
            c_prev <= head_slot; c_flags <= 32'd2; st <= S_COMMIT;
          end
        end
        S_UPDATE_CHECK: begin
          if (s_flags[0]) begin
            r_status <= ST_NOTFOUND; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else if (s_rev != arg_rev) begin
            // resourceVersion comparator: optimistic concurrency failed
            r_status <= ST_MISMATCH; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else begin
            c_prev <= head_slot; c_crev <= s_crev; c_flags <= 32'd0; st <= S_COMMIT;
          end
        end
        S_DELETE_CHECK: begin
          if (s_flags[0]) begin
            r_status <= ST_NOTFOUND; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else if (arg_rev != 64'd0 && s_rev != arg_rev) begin
            r_status <= ST_MISMATCH; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else begin
            c_prev <= head_slot; c_crev <= s_crev; c_flags <= 32'd1;
            arg_vptr <= s_vptr; arg_vlen <= s_vlen; arg_lease <= 64'd0;
            st <= S_COMMIT;
          end
        end
        S_REPLAY_CHECK: begin
          c_prev <= head_slot;
          if (arg_arg[1:0] == RK_CREATE) c_flags <= 32'd2;
          else begin c_flags <= (arg_arg[1:0] == RK_UPDATE) ? 32'd0 : 32'd1; c_crev <= s_crev; end
          st <= S_COMMIT;
        end

        // new directory entry
        S_DIR_ALLOC: begin
          if (dfree_top != 32'd0) begin
            dfree_top <= dfree_top - 32'd1; st <= S_DIR_POP;
          end else if (dir_top >= max_dir) begin
            r_status <= ST_FULL; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else begin
            dir_idx <= dir_top; dir_top <= dir_top + 32'd1; st <= S_HT_WR;
          end
        end
        S_DIR_POP:    if (step) begin dir_idx <= mem_rdata[31:0]; st <= S_HT_WR; end
        S_HT_WR:      if (step) st <= S_DIRW0_WR;
        S_DIRW0_WR:   if (step) begin wi <= 16'd0; st <= S_KEYCOPY_RD; end
        S_KEYCOPY_RD: if (step) begin wtmp <= mem_rdata; st <= S_KEYCOPY_WR; end
        S_KEYCOPY_WR: if (step) begin
          if (wi + 16'd1 >= kwords) st <= S_COMMIT;
          else begin wi <= wi + 16'd1; st <= S_KEYCOPY_RD; end
        end

        // commit a new revision
        S_COMMIT: begin
          if (op != OP_REPLAY && occ_q >= {32'd0, ring_mask}) begin   // rev_q + 1 - floor_q > ring_mask
            r_status <= ST_RINGFULL; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else begin
            if (op == OP_REPLAY) begin rev_q <= arg_rev - 64'd1; occ_q <= arg_rev - 64'd1 - floor_q; end
            if (sfree_top != 32'd0) begin
              sfree_top <= sfree_top - 32'd1; st <= S_SLOT_POP;
            end else if (slot_top >= max_slot) begin
              r_status <= ST_FULL; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
            end else begin
              new_slot <= slot_top; slot_top <= slot_top + 32'd1; st <= S_SW0;
            end
          end
        end
        S_SLOT_POP: if (step) begin new_slot <= mem_rdata[31:0]; st <= S_SW0; end
        S_SW0: if (step) begin
          rev_q <= rev_q + 64'd1;              // the revision counter: one step per change
          occ_q <= occ_q + 64'd1;
          if (c_flags[1]) c_crev <= rev_q + 64'd1;
          st <= S_SW1;
        end
        S_SW1: if (step) st <= S_SW2;
        S_SW2: if (step) st <= S_SW3;
        S_SW3: if (step) st <= S_SW4;
        S_SW4: if (step) st <= S_SW5;
        S_SW5: if (step) st <= S_HEAD_WR;
        S_HEAD_WR: if (step) st <= S_RING_WR;
        S_RING_WR: if (step) begin
          s_rev <= rev_q; s_crev <= c_crev; s_prev <= c_prev; s_dir <= dir_idx;
          s_lease <= arg_lease; s_vptr <= arg_vptr; s_vlen <= arg_vlen; s_flags <= c_flags;
          cur_slot <= new_slot; sub_i <= fo_first; match_q <= '0;
          st <= S_FO_SUB;
        end

        // watch fan-out
        S_FO_SUB: begin
          if (sub_i >= NSUB) st <= S_FO_EMIT;
          else if (step) begin
            sub_len <= mem_rdata[15:0];
            if (!mem_rdata[63]
                || (mem_rdata[62] && mem_rdata[15:0] != klen)
                || (!mem_rdata[62] && mem_rdata[15:0] > klen)) st <= S_FO_NEXT;
            else if (mem_rdata[15:0] == 16'd0) begin
              match_q[sub_i[SUBW-1:0]] <= 1'b1; st <= S_FO_NEXT;
            end else begin wi <= 16'd0; st <= S_FO_CMP_A; end
          end
        end
        S_FO_CMP_A: if (step) begin wtmp <= mem_rdata; st <= S_FO_CMP_B; end
        S_FO_CMP_B: if (step) begin
          if (((mem_rdata ^ wtmp) & byte_mask(sub_len, wi)) != 64'd0) st <= S_FO_NEXT;
          else if (wi + 16'd1 >= words_of(sub_len)) begin
            match_q[sub_i[SUBW-1:0]] <= 1'b1; st <= S_FO_NEXT;
          end else begin wi <= wi + 16'd1; st <= S_FO_CMP_A; end
        end
        S_FO_NEXT: begin sub_i <= fo_next; st <= S_FO_SUB; end
        S_FO_EMIT: begin
          if (!ev_valid) begin
            ev_valid <= 1'b1; ev_rev <= rev_q; ev_slot <= new_slot; ev_match <= match_q;
            r_status <= ST_OK; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end
        end

        // SCAN: prefix match over the directory
        S_SCAN_DIR: begin
          if (iter_dir >= dir_top) begin
            r_status <= ST_OK; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else if (step) begin
            if (!mem_rdata[0] || mem_rdata[31:16] < klen) st <= S_SCAN_NEXT;
            else if (klen == 16'd0) st <= S_SCAN_HEAD;
            else begin wi <= 16'd0; st <= S_SCAN_CMP_A; end
          end
        end
        S_SCAN_CMP_A: if (step) begin wtmp <= mem_rdata; st <= S_SCAN_CMP_B; end
        S_SCAN_CMP_B: if (step) begin
          if (((mem_rdata ^ wtmp) & byte_mask(klen, wi)) != 64'd0) st <= S_SCAN_NEXT;
          else if (wi + 16'd1 >= kwords) st <= S_SCAN_HEAD;
          else begin wi <= wi + 16'd1; st <= S_SCAN_CMP_A; end
        end
        S_SCAN_HEAD: if (step) begin cur_slot <= mem_rdata[31:0]; rs_ret <= S_SCAN_CHECK; st <= S_RS_W0; end
        S_SCAN_CHECK: begin
          if (arg_rev == 64'd0 || s_rev <= arg_rev) begin
            if (s_flags[0] && !arg_arg[0]) st <= S_SCAN_NEXT;
            else st <= S_SCAN_EMIT;
          end else if (s_prev == NULL_SLOT) st <= S_SCAN_NEXT;
          else begin cur_slot <= s_prev; rs_ret <= S_SCAN_CHECK; st <= S_RS_W0; end
        end
        S_SCAN_EMIT: begin
          dir_idx <= iter_dir; count_q <= count_q + 32'd1;
          r_status <= ST_OK; r_last <= 1'b0; after_resp <= S_SCAN_NEXT; st <= S_RESP;
        end
        S_SCAN_NEXT: begin iter_dir <= iter_dir + 32'd1; st <= S_SCAN_DIR; end

        // HIST: committed changes in a revision window whose key matches
        S_HIST_RING: begin
          if (iter_rev > arg_rev2 || iter_rev > rev_q) begin
            r_status <= ST_OK; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else if (step) begin
            cur_slot <= mem_rdata[31:0]; rs_ret <= S_HIST_DIRW0; st <= S_RS_W0;
          end
        end
        S_HIST_DIRW0: if (step) begin
          // arg[1]: exact key match, otherwise prefix match
          if (arg_arg[1] ? (mem_rdata[31:16] != klen) : (mem_rdata[31:16] < klen)) st <= S_HIST_NEXT;
          else if (klen == 16'd0) st <= S_HIST_EMIT;
          else begin wi <= 16'd0; st <= S_HIST_CMP_A; end
        end
        S_HIST_CMP_A: if (step) begin wtmp <= mem_rdata; st <= S_HIST_CMP_B; end
        S_HIST_CMP_B: if (step) begin
          if (((mem_rdata ^ wtmp) & byte_mask(klen, wi)) != 64'd0) st <= S_HIST_NEXT;
          else if (wi + 16'd1 >= kwords) st <= S_HIST_EMIT;
          else begin wi <= wi + 16'd1; st <= S_HIST_CMP_A; end
        end
        S_HIST_EMIT: begin
          dir_idx <= s_dir; count_q <= count_q + 32'd1;
          r_status <= ST_OK; r_last <= 1'b0; after_resp <= S_HIST_NEXT; st <= S_RESP;
        end
        S_HIST_NEXT: begin iter_rev <= iter_rev + 64'd1; st <= S_HIST_RING; end

        // program a subscription: cmd_rev[0] active, cmd_rev[1] exact, cmd_arg index
        S_SUB_W0: if (step) begin
          wi <= 16'd0;
          sub_act[arg_arg[SUBW-1:0]] <= arg_rev[0];
          r_status <= ST_OK; r_last <= 1'b1; after_resp <= S_IDLE;
          st <= (kwords == 16'd0) ? S_RESP : S_SUB_RD;
        end
        S_SUB_RD: if (step) begin wtmp <= mem_rdata; st <= S_SUB_WR; end
        S_SUB_WR: if (step) begin
          if (wi + 16'd1 >= kwords) st <= S_RESP;
          else begin wi <= wi + 16'd1; st <= S_SUB_RD; end
        end

        // COMPACT: free versions superseded at or before the compaction revision
        S_CP_RING: begin
          if (iter_rev > arg_rev || iter_rev > rev_q) begin
            if (arg_rev > floor_q) begin
              floor_q <= (arg_rev > rev_q) ? rev_q : arg_rev;
              occ_q   <= (arg_rev > rev_q) ? 64'd0 : rev_q - arg_rev;
            end
            r_status <= ST_OK; r_last <= 1'b1; after_resp <= S_IDLE; st <= S_RESP;
          end else if (step) begin
            cp_slot <= mem_rdata[31:0]; cur_slot <= mem_rdata[31:0];
            rs_ret <= S_CP_HEAD; st <= S_RS_W0;
          end
        end
        S_CP_HEAD: if (step) begin
          head_slot <= mem_rdata[31:0]; cp_walk <= mem_rdata[31:0]; dir_idx <= s_dir;
          st <= S_CP_WALK_W0;
        end
        S_CP_WALK_W0: if (step) begin
          if (mem_rdata <= arg_rev) st <= S_CP_DECIDE;
          else st <= S_CP_WALK_W2;
        end
        S_CP_WALK_W2: if (step) begin
          cp_walk <= mem_rdata[63:32];
          st <= (mem_rdata[63:32] == NULL_SLOT) ? S_CP_DECIDE : S_CP_WALK_W0;
        end
        S_CP_DECIDE: begin
          if (cp_walk != cp_slot) st <= S_CP_FREE_SLOT;                       // superseded
          else if (s_flags[0] && head_slot == cp_slot) st <= S_CP_DIR_RD;    // deleted key
          else st <= S_CP_NEXT;                                              // still visible
        end
        S_CP_FREE_SLOT: if (step) begin sfree_top <= sfree_top + 32'd1; st <= S_CP_EMIT; end
        S_CP_DIR_RD:    if (step) begin cp_bucket <= mem_rdata[63:32]; st <= S_CP_HT_TOMB; end
        S_CP_HT_TOMB:   if (step) st <= S_CP_DIR_KILL;
        S_CP_DIR_KILL:  if (step) st <= S_CP_FREE_DIR;
        S_CP_FREE_DIR:  if (step) begin dfree_top <= dfree_top + 32'd1; st <= S_CP_FREE_SLOT; end
        S_CP_EMIT: begin
          cur_slot <= cp_slot; count_q <= count_q + 32'd1;
          r_status <= ST_OK; r_last <= 1'b0; after_resp <= S_CP_NEXT; st <= S_RESP;
        end
        S_CP_NEXT: begin iter_rev <= iter_rev + 64'd1; st <= S_CP_RING; end

        // response
        S_RESP: begin
          resp_valid <= 1'b1;
          resp_status <= r_status; resp_last <= r_last; resp_rev <= rev_q;
          resp_slot <= cur_slot; resp_dir <= dir_idx;
          rec_rev <= s_rev; rec_crev <= s_crev; rec_prev <= s_prev; rec_lease <= s_lease;
          rec_vptr <= s_vptr; rec_vlen <= s_vlen; rec_flags <= s_flags; resp_count <= count_q;
          st <= S_RESP_WAIT;
        end
        S_RESP_WAIT: begin
          if (resp_ready) begin resp_valid <= 1'b0; st <= after_resp; end
        end

        default: st <= S_IDLE;
      endcase
    end
  end

  logic unused;
  assign unused = ^{arg_rev2[63:32], cand_dir[31], dir_idx[31], s_dir[31], iter_dir[31]};

endmodule
