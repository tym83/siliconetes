// Generic level-triggered reconcile engine.
//
// Holds a desired-state table and an observed-state table of N entries each
// (valid, 32-bit object key hash, 32-bit spec hash, replica count). On every
// kick it compares the two tables and emits the actions that move observed
// towards desired, in a fixed order:
//   1. desired entries by ascending index: CREATE (key absent from observed),
//      UPDATE (spec hash differs), SCALE (replica count differs, signed delta);
//      an entry that needs both emits UPDATE first, then SCALE;
//   2. observed entries by ascending index: DELETE (key absent from desired).
// The engine never edits its own tables, so a pass over converged tables emits
// nothing, and a repeated kick without new observations emits the same actions.
// Kicks that arrive during a pass are coalesced into one more pass.
// Keys are expected to be unique per table; on duplicates the lowest index wins.
module reconciler #(
    parameter int N  = 16,              // entries per table
    parameter int RW = 16,              // replica count width
    localparam int IW = (N > 1) ? $clog2(N) : 1
) (
    input  logic          clk,
    input  logic          rst,
    // Table write port (firmware). Accepted when wr_en && wr_ready.
    input  logic          wr_en,
    output logic          wr_ready,     // low during a pass
    input  logic          wr_tbl,       // 0: desired, 1: observed
    input  logic [IW-1:0] wr_idx,
    input  logic          wr_vld,       // 0 clears the entry
    input  logic [31:0]   wr_key,
    input  logic [31:0]   wr_spec,
    input  logic [RW-1:0] wr_rep,
    // Event fabric.
    input  logic          kick,
    output logic          busy,
    // Action stream.
    output logic          act_valid,
    input  logic          act_ready,
    output logic [2:0]    act_op,       // 1 CREATE, 2 UPDATE, 3 SCALE, 4 DELETE
    output logic [31:0]   act_key,
    output logic [31:0]   act_spec,     // desired spec (observed spec for DELETE)
    output logic [31:0]   act_arg,      // CREATE: replicas, SCALE: signed delta, else 0
    // Pass status.
    output logic          done,         // one-cycle pulse at the end of a pass
    output logic [15:0]   pass_actions, // actions emitted by the last pass
    output logic [15:0]   pass_cycles   // cycles from start to done of the last pass
);
  localparam logic [2:0] OP_CREATE = 3'd1, OP_UPDATE = 3'd2, OP_SCALE = 3'd3, OP_DELETE = 3'd4;

  logic          d_vld [N];
  logic [31:0]   d_key [N];
  logic [31:0]   d_spec[N];
  logic [RW-1:0] d_rep [N];
  logic          o_vld [N];
  logic [31:0]   o_key [N];
  logic [31:0]   o_spec[N];
  logic [RW-1:0] o_rep [N];

  typedef enum logic [1:0] {S_IDLE, S_DESIRED, S_OBSERVED, S_DONE} state_t;
  state_t        state;
  logic [IW-1:0] idx;
  logic          scale_phase;   // desired entry already emitted UPDATE, SCALE pending
  logic          kick_pend;
  logic [15:0]   n_act, n_cyc;

  // Associative search: current desired entry in observed, current observed entry in desired.
  logic          o_hit, d_hit;
  logic [IW-1:0] o_hit_idx;
  always_comb begin
    o_hit = 1'b0; o_hit_idx = '0; d_hit = 1'b0;
    for (int k = N - 1; k >= 0; k--) begin
      if (o_vld[k] && o_key[k] == d_key[idx]) begin o_hit = 1'b1; o_hit_idx = IW'(k); end
      if (d_vld[k] && d_key[k] == o_key[idx]) d_hit = 1'b1;
    end
  end

  // Decide the action for the current entry.
  logic          need, last_entry, advance;
  logic [2:0]    op;
  logic [31:0]   spec_v, arg_v;
  logic          spec_diff, rep_diff;
  logic [RW:0]   delta;
  always_comb begin
    spec_diff = d_spec[idx] != o_spec[o_hit_idx];
    rep_diff  = d_rep[idx]  != o_rep[o_hit_idx];
    delta     = {1'b0, d_rep[idx]} - {1'b0, o_rep[o_hit_idx]};
    need = 1'b0; op = OP_CREATE; spec_v = d_spec[idx]; arg_v = 32'd0;
    if (state == S_DESIRED && d_vld[idx]) begin
      if (!o_hit) begin
        need = 1'b1; op = OP_CREATE; arg_v = 32'(d_rep[idx]);
      end else if (spec_diff && !scale_phase) begin
        need = 1'b1; op = OP_UPDATE;
      end else if (rep_diff) begin
        need = 1'b1; op = OP_SCALE; arg_v = 32'(signed'(delta));
      end
    end else if (state == S_OBSERVED && o_vld[idx] && !d_hit) begin
      need = 1'b1; op = OP_DELETE; spec_v = o_spec[idx];
    end
    last_entry = (idx == IW'(N - 1));
    // Move to the next entry unless the output slot is busy or an UPDATE still owes a SCALE.
    advance = !(need && act_valid && !act_ready) &&
              !(need && op == OP_UPDATE && rep_diff);
  end

  assign busy     = (state != S_IDLE);
  assign wr_ready = !busy;

  always_ff @(posedge clk) begin
    if (rst) begin
      for (int k = 0; k < N; k++) begin
        d_vld[k] <= 1'b0; d_key[k] <= '0; d_spec[k] <= '0; d_rep[k] <= '0;
        o_vld[k] <= 1'b0; o_key[k] <= '0; o_spec[k] <= '0; o_rep[k] <= '0;
      end
      state <= S_IDLE; idx <= '0; scale_phase <= 1'b0; kick_pend <= 1'b0;
      act_valid <= 1'b0; act_op <= '0; act_key <= '0; act_spec <= '0; act_arg <= '0;
      done <= 1'b0; pass_actions <= '0; pass_cycles <= '0; n_act <= '0; n_cyc <= '0;
    end else begin
      done <= 1'b0;
      if (act_valid && act_ready) act_valid <= 1'b0;
      if (kick) kick_pend <= 1'b1;
      if (wr_en && wr_ready) begin
        if (wr_tbl) begin
          o_vld[wr_idx] <= wr_vld; o_key[wr_idx] <= wr_key; o_spec[wr_idx] <= wr_spec; o_rep[wr_idx] <= wr_rep;
        end else begin
          d_vld[wr_idx] <= wr_vld; d_key[wr_idx] <= wr_key; d_spec[wr_idx] <= wr_spec; d_rep[wr_idx] <= wr_rep;
        end
      end
      if (state != S_IDLE) n_cyc <= n_cyc + 16'd1;
      case (state)
        S_IDLE: if (kick || kick_pend) begin
          kick_pend <= 1'b0;   // this pass serves every kick seen so far
          state <= S_DESIRED; idx <= '0; scale_phase <= 1'b0; n_act <= '0; n_cyc <= 16'd1;
        end
        S_DESIRED, S_OBSERVED: begin
          if (need && !(act_valid && !act_ready)) begin
            act_valid <= 1'b1; act_op <= op; act_key <= (state == S_DESIRED) ? d_key[idx] : o_key[idx];
            act_spec <= spec_v; act_arg <= arg_v; n_act <= n_act + 16'd1;
            scale_phase <= (op == OP_UPDATE);
          end
          if (advance) begin
            scale_phase <= 1'b0;
            idx <= last_entry ? '0 : idx + 1'b1;
            if (last_entry) state <= (state == S_DESIRED) ? S_OBSERVED : S_DONE;
          end
        end
        default: if (!act_valid || act_ready) begin   // S_DONE: wait until the last action left
          done <= 1'b1; pass_actions <= n_act; pass_cycles <= n_cyc; state <= S_IDLE;
        end
      endcase
    end
  end

endmodule
