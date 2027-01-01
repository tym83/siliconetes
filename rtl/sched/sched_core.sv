// Hardware pod scheduler: filter, score and pick one node for one pod.
//
// The node table (N entries) is loaded by firmware through a single-entry write
// port, so a GPU hot-plug or a node condition change rewrites one entry. A pod
// request scans the table one node per cycle through a two-stage pipeline:
//   stage 1 (filter + score): fit (cpu, memory, GPUs), required labels present,
//            every taint tolerated, node Ready, node not unschedulable;
//            score = (s_cpu + s_mem) / 2 with
//            s_r = min(100, ((free_r - req_r) * recip_r) >> 16), recip_r = floor(100 * 2^16 / alloc_r)
//            (kube-scheduler NodeResourcesFit, LeastAllocated, cpu and memory weight 1);
//   stage 2 (select): keep the feasible node with the highest score; on equal
//            scores the lowest index wins (kube-scheduler picks randomly).
// The reciprocal of the allocatable capacity is computed by firmware when it
// writes the entry, so the datapath has multipliers but no divider.
// With req_assume=1 the chosen node's free resources are reduced by the request
// in the cycle the result appears (the "assume" step of kube-scheduler).
module sched_core #(
    parameter int N = 16,
    localparam int IW = (N > 1) ? $clog2(N) : 1
) (
    input  logic          clk,
    input  logic          rst,
    // Node table write port, accepted when wr_en && wr_ready.
    input  logic          wr_en,
    output logic          wr_ready,
    input  logic [IW-1:0] wr_idx,
    input  logic [19:0]   wr_cpu_free,     // millicores
    input  logic [19:0]   wr_mem_free,     // MiB
    input  logic [7:0]    wr_gpu_free,
    input  logic [19:0]   wr_cpu_recip,    // floor(100 * 2^16 / allocatable millicores)
    input  logic [19:0]   wr_mem_recip,    // floor(100 * 2^16 / allocatable MiB)
    input  logic [31:0]   wr_labels,       // label bitmask (bit = label key=value id)
    input  logic [15:0]   wr_taints,       // NoSchedule taint bitmask
    input  logic          wr_node_ready,   // Ready condition
    input  logic          wr_node_unsched, // spec.unschedulable (cordon)
    // Pod request.
    input  logic          req_valid,
    output logic          req_ready,
    input  logic [19:0]   req_cpu,
    input  logic [19:0]   req_mem,
    input  logic [7:0]    req_gpu,
    input  logic [31:0]   req_labels,      // required labels (nodeSelector)
    input  logic [15:0]   req_tols,        // tolerated taints
    input  logic          req_assume,
    // Result, held until res_ready.
    output logic          res_valid,
    input  logic          res_ready,
    output logic          res_none,        // no feasible node
    output logic [IW-1:0] res_node,
    output logic [6:0]    res_score,       // 0..100
    output logic [15:0]   res_cycles       // request accept to result valid
);
  logic [19:0] n_cpu [N];
  logic [19:0] n_mem [N];
  logic [7:0]  n_gpu [N];
  logic [19:0] n_crc [N];
  logic [19:0] n_mrc [N];
  logic [31:0] n_lab [N];
  logic [15:0] n_tnt [N];
  logic        n_rdy [N];
  logic        n_uns [N];

  typedef enum logic [1:0] {S_IDLE, S_SCAN, S_RESULT} state_t;
  state_t state;

  // Latched request.
  logic [19:0] q_cpu, q_mem;
  logic [7:0]  q_gpu;
  logic [31:0] q_lab;
  logic [15:0] q_tol;
  logic        q_assume;

  logic [IW-1:0] idx;          // node entering stage 1
  logic          s1_go;        // stage 1 holds a node this cycle
  logic          last_issued;

  // Stage 1: filter and score node idx.
  logic        fit, ok;
  logic [19:0] cpu_left, mem_left;
  logic [23:0] cpu_q, mem_q;     // product >> 16
  logic [6:0]  cpu_s, mem_s;
  logic [7:0]  sc;
  always_comb begin
    fit      = n_cpu[idx] >= q_cpu && n_mem[idx] >= q_mem && n_gpu[idx] >= q_gpu;
    ok       = fit && ((n_lab[idx] & q_lab) == q_lab) && ((n_tnt[idx] & ~q_tol) == 16'd0) &&
               n_rdy[idx] && !n_uns[idx];
    cpu_left = n_cpu[idx] - q_cpu;
    mem_left = n_mem[idx] - q_mem;
    cpu_q    = 24'((40'(cpu_left) * 40'(n_crc[idx])) >> 16);
    mem_q    = 24'((40'(mem_left) * 40'(n_mrc[idx])) >> 16);
    cpu_s    = (cpu_q > 24'd100) ? 7'd100 : cpu_q[6:0];  // clamp: free > allocatable
    mem_s    = (mem_q > 24'd100) ? 7'd100 : mem_q[6:0];
    sc       = ({1'b0, cpu_s} + {1'b0, mem_s}) >> 1;
  end

  // Stage 1 -> 2 register.
  logic          p_vld, p_ok, p_last;
  logic [IW-1:0] p_idx;
  logic [7:0]    p_sc;

  // Stage 2: running best.
  logic          b_found;
  logic [IW-1:0] b_idx;
  logic [7:0]    b_sc;
  logic          take;
  assign take = p_vld && p_ok && (!b_found || p_sc > b_sc);

  logic [15:0] cyc;

  assign req_ready = (state == S_IDLE);
  assign wr_ready  = (state == S_IDLE);
  assign s1_go     = (state == S_SCAN) && !last_issued;

  always_ff @(posedge clk) begin
    if (rst) begin
      for (int k = 0; k < N; k++) begin
        n_cpu[k] <= '0; n_mem[k] <= '0; n_gpu[k] <= '0; n_crc[k] <= '0; n_mrc[k] <= '0;
        n_lab[k] <= '0; n_tnt[k] <= '0; n_rdy[k] <= 1'b0; n_uns[k] <= 1'b0;
      end
      state <= S_IDLE; idx <= '0; last_issued <= 1'b0;
      q_cpu <= '0; q_mem <= '0; q_gpu <= '0; q_lab <= '0; q_tol <= '0; q_assume <= 1'b0;
      p_vld <= 1'b0; p_ok <= 1'b0; p_last <= 1'b0; p_idx <= '0; p_sc <= '0;
      b_found <= 1'b0; b_idx <= '0; b_sc <= '0; cyc <= '0;
      res_valid <= 1'b0; res_none <= 1'b1; res_node <= '0; res_score <= '0; res_cycles <= '0;
    end else begin
      if (wr_en && wr_ready) begin
        n_cpu[wr_idx] <= wr_cpu_free;  n_mem[wr_idx] <= wr_mem_free;  n_gpu[wr_idx] <= wr_gpu_free;
        n_crc[wr_idx] <= wr_cpu_recip; n_mrc[wr_idx] <= wr_mem_recip; n_lab[wr_idx] <= wr_labels;
        n_tnt[wr_idx] <= wr_taints;    n_rdy[wr_idx] <= wr_node_ready; n_uns[wr_idx] <= wr_node_unsched;
      end
      if (state != S_IDLE) cyc <= cyc + 16'd1;
      case (state)
        S_IDLE: if (req_valid) begin
          q_cpu <= req_cpu; q_mem <= req_mem; q_gpu <= req_gpu; q_lab <= req_labels;
          q_tol <= req_tols; q_assume <= req_assume;
          idx <= '0; last_issued <= 1'b0; b_found <= 1'b0; p_vld <= 1'b0; cyc <= 16'd1;
          state <= S_SCAN;
        end
        S_SCAN: begin
          // stage 1 -> 2
          p_vld <= s1_go; p_ok <= ok; p_idx <= idx; p_sc <= sc; p_last <= (idx == IW'(N - 1));
          if (s1_go) begin
            if (idx == IW'(N - 1)) last_issued <= 1'b1; else idx <= idx + 1'b1;
          end
          // stage 2
          if (take) begin b_found <= 1'b1; b_idx <= p_idx; b_sc <= p_sc; end
          if (p_vld && p_last) begin
            res_valid  <= 1'b1;
            res_none   <= !(take || b_found);
            res_node   <= take ? p_idx : b_idx;
            res_score  <= 7'(take ? p_sc : b_sc);
            res_cycles <= cyc;
            if (q_assume && (take || b_found)) begin
              n_cpu[take ? p_idx : b_idx] <= n_cpu[take ? p_idx : b_idx] - q_cpu;
              n_mem[take ? p_idx : b_idx] <= n_mem[take ? p_idx : b_idx] - q_mem;
              n_gpu[take ? p_idx : b_idx] <= n_gpu[take ? p_idx : b_idx] - q_gpu;
            end
            state <= S_RESULT;
          end
        end
        default: if (res_ready) begin   // S_RESULT
          res_valid <= 1'b0; state <= S_IDLE;
        end
      endcase
    end
  end

endmodule
