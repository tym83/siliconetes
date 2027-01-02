// Cluster network card, stages (b) and (c): security identity and NetworkPolicy.
//
//   P1: identity CAM lookup of the source IP and of the destination IP after
//       DNAT (the backend pod). An address missing from the table gets the
//       reserved identity WORLD (2), as in Cilium. Each identity entry also
//       carries two flags set by firmware: "selected by an ingress policy" and
//       "selected by an egress policy" (the pod is isolated in that direction).
//   P2: rule match. A rule is an allow rule of an upstream NetworkPolicy,
//       compiled by firmware to (direction, subject identity, peer identity or
//       0 = any, protocol or 0 = any, destination port range). Ingress rules
//       apply to the destination identity, egress rules to the source identity;
//       ports are the destination port after DNAT (the pod port).
//       Verdict: allowed = (dst not ingress-isolated or an ingress rule matches)
//       and (src not egress-isolated or an egress rule matches): default deny
//       once a policy selects the pod, default allow otherwise.
module netcard_policy #(
    parameter int I = 16,    // identity entries
    parameter int R = 16,    // rules
    parameter int PAW = 10,  // programming address width
    localparam int RW = (R > 1) ? $clog2(R) : 1,
    localparam int IW = (I > 1) ? $clog2(I) : 1
) (
    input  logic          clk,
    input  logic          rst,
    input  logic          prog_valid,
    input  logic [2:0]    prog_tbl,
    /* verilator lint_off UNUSEDSIGNAL */   // shared bus: each table uses its own bits
    input  logic [PAW-1:0] prog_addr,
    input  logic [79:0]   prog_data,
    /* verilator lint_on UNUSEDSIGNAL */
    input  logic          in_valid,
    input  logic [31:0]   in_src,
    input  logic [31:0]   in_dst,       // after DNAT
    input  logic [7:0]    in_proto,
    input  logic [15:0]   in_dport,     // after DNAT
    output logic          out_valid,
    output logic [15:0]   out_src_id,
    output logic [15:0]   out_dst_id,
    output logic          out_allow,
    output logic          out_ing_hit,  // an ingress rule matched (and dst is isolated)
    output logic [RW-1:0] out_ing_rule, // lowest matching ingress rule
    output logic          out_egr_hit,
    output logic [RW-1:0] out_egr_rule
);
  localparam logic [2:0]  T_IDENT = 3'd3, T_RULE = 3'd4;
  localparam logic [15:0] ID_WORLD = 16'd2;

  logic        id_vld [I];
  logic [31:0] id_ip  [I];
  logic [15:0] id_num [I];
  logic        id_ing [I];
  logic        id_egr [I];

  logic        r_vld  [R];
  logic        r_egr  [R];
  logic [15:0] r_subj [R];
  logic [15:0] r_peer [R];
  logic [7:0]  r_prot [R];
  logic [15:0] r_lo   [R];
  logic [15:0] r_hi   [R];

  // ---- P1 ----
  logic [15:0] sid, did;
  logic        s_egr_iso, d_ing_iso;
  always_comb begin
    sid = ID_WORLD; did = ID_WORLD; s_egr_iso = 1'b0; d_ing_iso = 1'b0;
    for (int k = I - 1; k >= 0; k--) begin
      if (id_vld[k] && id_ip[k] == in_src) begin sid = id_num[k]; s_egr_iso = id_egr[k]; end
      if (id_vld[k] && id_ip[k] == in_dst) begin did = id_num[k]; d_ing_iso = id_ing[k]; end
    end
  end

  logic        p1_vld, p1_s_egr, p1_d_ing;
  logic [15:0] p1_sid, p1_did, p1_dport;
  logic [7:0]  p1_proto;

  // ---- P2 ----
  logic          ing_any, egr_any;
  logic [RW-1:0] ing_idx, egr_idx;
  always_comb begin
    ing_any = 1'b0; egr_any = 1'b0; ing_idx = '0; egr_idx = '0;
    for (int k = R - 1; k >= 0; k--) begin
      if (r_vld[k] && (r_prot[k] == 8'd0 || r_prot[k] == p1_proto) &&
          p1_dport >= r_lo[k] && p1_dport <= r_hi[k]) begin
        if (!r_egr[k] && r_subj[k] == p1_did && (r_peer[k] == 16'd0 || r_peer[k] == p1_sid)) begin
          ing_any = 1'b1; ing_idx = RW'(k);
        end
        if (r_egr[k] && r_subj[k] == p1_sid && (r_peer[k] == 16'd0 || r_peer[k] == p1_did)) begin
          egr_any = 1'b1; egr_idx = RW'(k);
        end
      end
    end
  end

  always_ff @(posedge clk) begin
    if (rst) begin
      for (int k = 0; k < I; k++) begin
        id_vld[k] <= 1'b0; id_ip[k] <= '0; id_num[k] <= '0; id_ing[k] <= 1'b0; id_egr[k] <= 1'b0;
      end
      for (int k = 0; k < R; k++) begin
        r_vld[k] <= 1'b0; r_egr[k] <= 1'b0; r_subj[k] <= '0; r_peer[k] <= '0; r_prot[k] <= '0;
        r_lo[k] <= '0; r_hi[k] <= '0;
      end
      p1_vld <= 1'b0; p1_s_egr <= 1'b0; p1_d_ing <= 1'b0; p1_sid <= '0; p1_did <= '0;
      p1_dport <= '0; p1_proto <= '0;
      out_valid <= 1'b0; out_src_id <= '0; out_dst_id <= '0; out_allow <= 1'b0;
      out_ing_hit <= 1'b0; out_ing_rule <= '0; out_egr_hit <= 1'b0; out_egr_rule <= '0;
    end else begin
      if (prog_valid && prog_tbl == T_IDENT) begin
        id_vld[prog_addr[IW-1:0]] <= prog_data[0];     id_ip[prog_addr[IW-1:0]]  <= prog_data[32:1];
        id_num[prog_addr[IW-1:0]] <= prog_data[48:33]; id_ing[prog_addr[IW-1:0]] <= prog_data[49];
        id_egr[prog_addr[IW-1:0]] <= prog_data[50];
      end
      if (prog_valid && prog_tbl == T_RULE) begin
        r_vld[prog_addr[RW-1:0]]  <= prog_data[0];      r_egr[prog_addr[RW-1:0]]  <= prog_data[1];
        r_subj[prog_addr[RW-1:0]] <= prog_data[17:2];   r_peer[prog_addr[RW-1:0]] <= prog_data[33:18];
        r_prot[prog_addr[RW-1:0]] <= prog_data[41:34];  r_lo[prog_addr[RW-1:0]]   <= prog_data[57:42];
        r_hi[prog_addr[RW-1:0]]   <= prog_data[73:58];
      end
      p1_vld <= in_valid; p1_sid <= sid; p1_did <= did; p1_s_egr <= s_egr_iso; p1_d_ing <= d_ing_iso;
      p1_dport <= in_dport; p1_proto <= in_proto;
      out_valid    <= p1_vld;
      out_src_id   <= p1_sid;
      out_dst_id   <= p1_did;
      out_allow    <= (!p1_d_ing || ing_any) && (!p1_s_egr || egr_any);
      out_ing_hit  <= p1_d_ing && ing_any;
      out_ing_rule <= ing_idx;
      out_egr_hit  <= p1_s_egr && egr_any;
      out_egr_rule <= egr_idx;
    end
  end

endmodule
