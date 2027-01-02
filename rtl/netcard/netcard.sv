// Cluster network card datapath: the functions of CNI routing, kube-proxy and
// NetworkPolicy in one pipeline, driven by the upstream objects Service,
// EndpointSlice and NetworkPolicy (compiled to tables by firmware).
//
// One parsed IPv4 header per cycle, no backpressure on the header path:
//   cycle 0  input register
//   1..2     netcard_lb:     Service lookup, Maglev backend, session affinity, DNAT
//   3..4     netcard_policy: identities of source and backend, policy verdict
//   5        output register, counters, flow-log record
// Latency is 6 cycles from hdr_valid to out_valid.
//
// Programming port (one write per cycle, always accepted), prog_tbl selects:
//   0 SVC      addr = service      data: [0] valid [32:1] VIP [48:33] port [56:49] proto
//                                        [57] ClientIP affinity [73:58] affinity timeout, s
//   1 EP       addr = svc*E + ep   data: [0] ready [32:1] pod IP [48:33] target port
//   2 MAGLEV   addr = svc*M + slot data: [log2 E - 1:0] endpoint index
//   3 IDENT    addr = entry        data: [0] valid [32:1] IP [48:33] identity
//                                        [49] ingress-isolated [50] egress-isolated
//   4 RULE     addr = rule         data: [0] valid [1] egress [17:2] subject identity
//                                        [33:18] peer identity (0 any) [41:34] proto (0 any)
//                                        [57:42] port low [73:58] port high
//   5 AFFINITY flush (clears the ClientIP affinity table)
// Counter read port (one-cycle latency), cnt_addr = {class[1:0], index[CAW-3:0]}; with the
// default CAW = 8: 0x00 + r rule r hits, 0x40 + s service s packets, 0x80 forwarded,
//   0x81 dropped by policy, 0x82 dropped without backend, 0x83 flow-log records lost.
// PAW and CAW default to the sky130 sizes; the emulator widens them with bigger tables.
module netcard #(
    parameter int S  = 4,     // services
    parameter int E  = 4,     // endpoints per service
    parameter int M  = 64,    // Maglev slots per service (power of two)
    parameter int A  = 16,    // affinity entries (power of two)
    parameter int I  = 16,    // identity entries
    parameter int R  = 16,    // policy rules
    parameter int FL = 8,     // flow-log FIFO depth (power of two)
    parameter int PAW = 10,   // programming address width: >= log2(S*M), log2(S*E), log2(I), log2(R)
    parameter int CAW = 8,    // counter address width: 2 class bits + index (>= log2(R), log2(S))
    localparam int SW = (S > 1) ? $clog2(S) : 1,
    localparam int EW = (E > 1) ? $clog2(E) : 1,
    localparam int RW = (R > 1) ? $clog2(R) : 1,
    localparam int FW = $clog2(FL)
) (
    input  logic          clk,
    input  logic          rst,
    // Programming port.
    input  logic          prog_valid,
    input  logic [2:0]    prog_tbl,
    input  logic [PAW-1:0] prog_addr,
    input  logic [79:0]   prog_data,
    // Parsed header in.
    input  logic          hdr_valid,
    input  logic [31:0]   hdr_src,
    input  logic [31:0]   hdr_dst,
    input  logic [7:0]    hdr_proto,
    input  logic [15:0]   hdr_sport,
    input  logic [15:0]   hdr_dport,
    input  logic [15:0]   now,          // seconds, from the RTC
    // Result per header.
    output logic          out_valid,
    output logic [1:0]    out_verdict,  // 0 forward, 1 drop (policy), 2 drop (no backend)
    output logic [31:0]   out_dst,      // after DNAT
    output logic [15:0]   out_dport,
    output logic          out_svc_hit,
    output logic [SW-1:0] out_svc,
    output logic [EW-1:0] out_ep,
    output logic          out_aff_hit,
    output logic [15:0]   out_src_id,
    output logic [15:0]   out_dst_id,
    // Flow-log record stream: {src, dst, proto, sport, dport, verdict, backend IP, backend port}.
    output logic          fl_valid,
    input  logic          fl_ready,
    output logic [153:0]  fl_data,
    // Counters.
    input  logic [CAW-1:0] cnt_addr,
    output logic [31:0]   cnt_data
);
  // ---- cycle 0: input register ----
  logic        r0_vld;
  logic [31:0] r0_src, r0_dst;
  logic [7:0]  r0_proto;
  logic [15:0] r0_sport, r0_dport, r0_now;
  always_ff @(posedge clk) begin
    if (rst) begin
      r0_vld <= 1'b0; r0_src <= '0; r0_dst <= '0; r0_proto <= '0; r0_sport <= '0; r0_dport <= '0; r0_now <= '0;
    end else begin
      r0_vld <= hdr_valid; r0_src <= hdr_src; r0_dst <= hdr_dst; r0_proto <= hdr_proto;
      r0_sport <= hdr_sport; r0_dport <= hdr_dport; r0_now <= now;
    end
  end

  // ---- cycles 1..2: load balancing ----
  logic          lb_vld, lb_hit, lb_nobe, lb_aff;
  logic [SW-1:0] lb_svc;
  logic [EW-1:0] lb_ep;
  logic [31:0]   lb_dst;
  logic [15:0]   lb_dport;
  netcard_lb #(.S(S), .E(E), .M(M), .A(A), .PAW(PAW)) u_lb (
    .clk(clk), .rst(rst), .prog_valid(prog_valid), .prog_tbl(prog_tbl), .prog_addr(prog_addr),
    .prog_data(prog_data), .in_valid(r0_vld), .in_src(r0_src), .in_dst(r0_dst), .in_proto(r0_proto),
    .in_sport(r0_sport), .in_dport(r0_dport), .in_now(r0_now), .out_valid(lb_vld),
    .out_svc_hit(lb_hit), .out_svc(lb_svc), .out_ep(lb_ep), .out_no_backend(lb_nobe),
    .out_aff_hit(lb_aff), .out_dst(lb_dst), .out_dport(lb_dport)
  );

  // Original 5-tuple travels alongside: 2 cycles to meet lb_*, 4 to meet the policy result.
  localparam int TW = 104;
  logic [TW-1:0] tup [4];
  always_ff @(posedge clk) begin
    if (rst) for (int k = 0; k < 4; k++) tup[k] <= '0;
    else begin
      tup[0] <= {r0_src, r0_dst, r0_proto, r0_sport, r0_dport};
      for (int k = 1; k < 4; k++) tup[k] <= tup[k - 1];
    end
  end
  // tup[1] is aligned with lb_*; its proto field is tup[1][39:32].

  // ---- cycles 3..4: identity and policy ----
  logic          pl_vld, pl_allow, pl_ing_hit, pl_egr_hit;
  logic [15:0]   pl_sid, pl_did;
  logic [RW-1:0] pl_ing, pl_egr;
  netcard_policy #(.I(I), .R(R), .PAW(PAW)) u_pol (
    .clk(clk), .rst(rst), .prog_valid(prog_valid), .prog_tbl(prog_tbl), .prog_addr(prog_addr),
    .prog_data(prog_data), .in_valid(lb_vld), .in_src(tup[1][103:72]), .in_dst(lb_dst),
    .in_proto(tup[1][39:32]), .in_dport(lb_dport), .out_valid(pl_vld), .out_src_id(pl_sid),
    .out_dst_id(pl_did), .out_allow(pl_allow), .out_ing_hit(pl_ing_hit), .out_ing_rule(pl_ing),
    .out_egr_hit(pl_egr_hit), .out_egr_rule(pl_egr)
  );

  // LB results delayed 2 cycles to meet the policy result.
  localparam int LW = 2 + SW + EW + 1 + 32 + 16;
  logic [LW-1:0] lbd [2];
  always_ff @(posedge clk) begin
    if (rst) begin lbd[0] <= '0; lbd[1] <= '0; end
    else begin
      lbd[0] <= {lb_hit, lb_nobe, lb_svc, lb_ep, lb_aff, lb_dst, lb_dport};
      lbd[1] <= lbd[0];
    end
  end
  logic          d_hit, d_nobe, d_aff;
  logic [SW-1:0] d_svc;
  logic [EW-1:0] d_ep;
  logic [31:0]   d_dst;
  logic [15:0]   d_dport;
  assign {d_hit, d_nobe, d_svc, d_ep, d_aff, d_dst, d_dport} = lbd[1];
  logic [1:0] verdict;
  assign verdict = d_nobe ? 2'd2 : (pl_allow ? 2'd0 : 2'd1);

  // ---- cycle 5: output, counters, flow log ----
  logic [31:0] c_rule [R];
  logic [31:0] c_svc  [S];
  logic [31:0] c_fwd, c_dpol, c_dnobe, c_fllost;

  localparam int CIW = CAW - 1;   // index plus one spare bit, so the compare with R or S cannot overflow
  logic [1:0]     c_cls;
  logic [CIW-1:0] c_idx;
  assign c_cls = cnt_addr[CAW-1:CAW-2];
  assign c_idx = {1'b0, cnt_addr[CAW-3:0]};

  logic [153:0] fifo [FL];
  logic [FW:0]  wp, rp;
  logic         fifo_full, push, pop;
  assign fifo_full = (wp - rp) == (FW + 1)'(FL);
  assign fl_valid  = (wp != rp);
  assign fl_data   = fifo[rp[FW-1:0]];
  assign pop       = fl_valid && fl_ready;
  assign push      = pl_vld && (!fifo_full || pop);

  always_ff @(posedge clk) begin
    if (rst) begin
      out_valid <= 1'b0; out_verdict <= '0; out_dst <= '0; out_dport <= '0; out_svc_hit <= 1'b0;
      out_svc <= '0; out_ep <= '0; out_aff_hit <= 1'b0; out_src_id <= '0; out_dst_id <= '0;
      for (int k = 0; k < R; k++) c_rule[k] <= '0;
      for (int k = 0; k < S; k++) c_svc[k] <= '0;
      c_fwd <= '0; c_dpol <= '0; c_dnobe <= '0; c_fllost <= '0;
      wp <= '0; rp <= '0; cnt_data <= '0;
    end else begin
      out_valid <= pl_vld; out_verdict <= verdict; out_dst <= d_dst; out_dport <= d_dport;
      out_svc_hit <= d_hit; out_svc <= d_svc; out_ep <= d_ep; out_aff_hit <= d_aff;
      out_src_id <= pl_sid; out_dst_id <= pl_did;
      if (pl_vld) begin
        for (int k = 0; k < R; k++)
          if ((pl_ing_hit && pl_ing == RW'(k)) || (pl_egr_hit && pl_egr == RW'(k))) c_rule[k] <= c_rule[k] + 32'd1;
        if (d_hit) c_svc[d_svc] <= c_svc[d_svc] + 32'd1;
        case (verdict)
          2'd0:    c_fwd   <= c_fwd + 32'd1;
          2'd1:    c_dpol  <= c_dpol + 32'd1;
          default: c_dnobe <= c_dnobe + 32'd1;
        endcase
        if (!push) c_fllost <= c_fllost + 32'd1;
      end
      if (push) begin
        fifo[wp[FW-1:0]] <= {tup[3], verdict, d_dst, d_dport};
        wp <= wp + 1'b1;
      end
      if (pop) rp <= rp + 1'b1;
      // Counter read port: class cnt_addr[CAW-1:CAW-2], index below it.
      if (c_cls == 2'b00)      cnt_data <= (c_idx < CIW'(R)) ? c_rule[c_idx[RW-1:0]] : 32'd0;
      else if (c_cls == 2'b01) cnt_data <= (c_idx < CIW'(S)) ? c_svc[c_idx[SW-1:0]] : 32'd0;
      else if (c_cls == 2'b10) case (c_idx)
        CIW'(0): cnt_data <= c_fwd;
        CIW'(1): cnt_data <= c_dpol;
        CIW'(2): cnt_data <= c_dnobe;
        CIW'(3): cnt_data <= c_fllost;
        default: cnt_data <= 32'd0;
      endcase
      else cnt_data <= 32'd0;
    end
  end

endmodule
