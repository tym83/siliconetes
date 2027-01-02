// Cluster network card, stage (a): Service load balancing (kube-proxy function).
//
// Two pipeline stages, one packet header per cycle:
//   L1: Service CAM match on (VIP, port, proto); CRC-32 of the 5-tuple;
//       affinity table index.
//   L2: Maglev lookup slot = hash[log2(M)-1:0] in the service's M-slot table,
//       giving an endpoint index; ClientIP session affinity overrides it while
//       the affinity entry is fresh and its endpoint is ready; the affinity
//       entry is read, checked and rewritten in the same cycle, so back-to-back
//       packets of one client see each other's updates; endpoint table read and
//       DNAT.
// Tables are programmed from Service and EndpointSlice objects by firmware
// through the shared programming port (see netcard.sv for the layout).
module netcard_lb #(
    parameter int S = 4,      // services
    parameter int E = 4,      // endpoints per service
    parameter int M = 64,     // Maglev slots per service (power of two)
    parameter int A = 16,     // affinity entries (power of two)
    parameter int PAW = 10,   // programming address width
    localparam int SW = (S > 1) ? $clog2(S) : 1,
    localparam int EW = (E > 1) ? $clog2(E) : 1,
    localparam int MW = $clog2(M),
    localparam int AW = $clog2(A)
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
    input  logic [31:0]   in_dst,
    input  logic [7:0]    in_proto,
    input  logic [15:0]   in_sport,
    input  logic [15:0]   in_dport,
    input  logic [15:0]   in_now,       // seconds, from the RTC
    output logic          out_valid,
    output logic          out_svc_hit,
    output logic [SW-1:0] out_svc,
    output logic [EW-1:0] out_ep,
    output logic          out_no_backend,
    output logic          out_aff_hit,
    output logic [31:0]   out_dst,      // after DNAT
    output logic [15:0]   out_dport     // after DNAT
);
  localparam logic [2:0] T_SVC = 3'd0, T_EP = 3'd1, T_MAGLEV = 3'd2, T_AFF_FLUSH = 3'd5;

  // Service table.
  logic        sv_vld [S];
  logic [31:0] sv_vip [S];
  logic [15:0] sv_port[S];
  logic [7:0]  sv_prot[S];
  logic        sv_aff [S];
  logic [15:0] sv_tmo [S];
  // Endpoint table, index svc*E + ep.
  logic        ep_rdy [S*E];
  logic [31:0] ep_ip  [S*E];
  logic [15:0] ep_port[S*E];
  // Maglev lookup tables, index svc*M + slot. A RAM: not reset, firmware writes every slot.
  logic [EW-1:0] mg [S*M];
  // ClientIP affinity table.
  logic          af_vld [A];
  logic [SW-1:0] af_svc [A];
  logic [31:0]   af_cli [A];
  logic [EW-1:0] af_ep  [A];
  logic [15:0]   af_ts  [A];

  function automatic logic [31:0] crc32_5tuple(input logic [103:0] d);
    logic [31:0] c;
    c = 32'hFFFFFFFF;
    for (int i = 0; i < 13; i++)
      for (int b = 0; b < 8; b++)
        c = (c >> 1) ^ (((c[0] ^ d[103 - 8 * i - 7 + b]) != 1'b0) ? 32'hEDB88320 : 32'h0);
    crc32_5tuple = ~c;
  endfunction

  // ---- L1 ----
  logic          hit;
  logic [SW-1:0] svc;
  logic [AW-1:0] aidx;
  always_comb begin
    hit = 1'b0; svc = '0;
    for (int k = S - 1; k >= 0; k--)
      if (sv_vld[k] && sv_vip[k] == in_dst && sv_port[k] == in_dport && sv_prot[k] == in_proto) begin
        hit = 1'b1; svc = SW'(k);
      end
    aidx = '0;
    for (int k = 0; k < 32 / AW; k++) aidx = aidx ^ in_src[k * AW +: AW];
    aidx = aidx ^ AW'(svc);
  end

  logic          l1_vld, l1_hit;
  logic [SW-1:0] l1_svc;
  logic [AW-1:0] l1_aidx;
  logic [MW-1:0] l1_slot;
  logic [31:0]   l1_src, l1_dst;
  logic [15:0]   l1_dport, l1_now;

  // ---- L2 ----
  logic          a_fresh, a_use;
  logic [EW-1:0] ep_mg, ep_sel;
  logic [15:0]   a_age;
  logic [SW+EW-1:0] ep_at;
  always_comb begin
    ep_mg   = mg[{l1_svc, l1_slot}];
    a_age   = l1_now - af_ts[l1_aidx];
    a_fresh = af_vld[l1_aidx] && af_svc[l1_aidx] == l1_svc && af_cli[l1_aidx] == l1_src &&
              a_age <= sv_tmo[l1_svc] && ep_rdy[{l1_svc, af_ep[l1_aidx]}];
    a_use   = l1_hit && sv_aff[l1_svc] && a_fresh;
    ep_sel  = a_use ? af_ep[l1_aidx] : ep_mg;
    ep_at   = {l1_svc, ep_sel};
  end

  always_ff @(posedge clk) begin
    if (rst) begin
      for (int k = 0; k < S; k++) begin
        sv_vld[k] <= 1'b0; sv_vip[k] <= '0; sv_port[k] <= '0; sv_prot[k] <= '0; sv_aff[k] <= 1'b0; sv_tmo[k] <= '0;
      end
      for (int k = 0; k < S * E; k++) begin ep_rdy[k] <= 1'b0; ep_ip[k] <= '0; ep_port[k] <= '0; end
      for (int k = 0; k < A; k++) begin
        af_vld[k] <= 1'b0; af_svc[k] <= '0; af_cli[k] <= '0; af_ep[k] <= '0; af_ts[k] <= '0;
      end
      l1_vld <= 1'b0; l1_hit <= 1'b0; l1_svc <= '0; l1_aidx <= '0; l1_slot <= '0; l1_src <= '0;
      l1_dst <= '0; l1_dport <= '0; l1_now <= '0;
      out_valid <= 1'b0; out_svc_hit <= 1'b0; out_svc <= '0; out_ep <= '0; out_no_backend <= 1'b0;
      out_aff_hit <= 1'b0; out_dst <= '0; out_dport <= '0;
    end else begin
      // Programming port.
      if (prog_valid) begin
        case (prog_tbl)
          T_SVC: begin
            sv_vld[prog_addr[SW-1:0]]  <= prog_data[0];      sv_vip[prog_addr[SW-1:0]] <= prog_data[32:1];
            sv_port[prog_addr[SW-1:0]] <= prog_data[48:33];  sv_prot[prog_addr[SW-1:0]] <= prog_data[56:49];
            sv_aff[prog_addr[SW-1:0]]  <= prog_data[57];     sv_tmo[prog_addr[SW-1:0]] <= prog_data[73:58];
          end
          T_EP: begin
            ep_rdy[prog_addr[SW+EW-1:0]]  <= prog_data[0];   ep_ip[prog_addr[SW+EW-1:0]] <= prog_data[32:1];
            ep_port[prog_addr[SW+EW-1:0]] <= prog_data[48:33];
          end
          T_MAGLEV: mg[prog_addr[SW+MW-1:0]] <= prog_data[EW-1:0];
          T_AFF_FLUSH: for (int k = 0; k < A; k++) af_vld[k] <= 1'b0;
          default: ;
        endcase
      end
      // L1 register.
      l1_vld <= in_valid; l1_hit <= hit; l1_svc <= svc; l1_aidx <= aidx;
      l1_slot <= MW'(crc32_5tuple({in_src, in_dst, in_sport, in_dport, in_proto}));
      l1_src <= in_src; l1_dst <= in_dst; l1_dport <= in_dport; l1_now <= in_now;
      // L2: affinity refresh (same cycle as the read) and DNAT.
      if (l1_vld && l1_hit && sv_aff[l1_svc] && ep_rdy[ep_at]) begin
        af_vld[l1_aidx] <= 1'b1; af_svc[l1_aidx] <= l1_svc; af_cli[l1_aidx] <= l1_src;
        af_ep[l1_aidx] <= ep_sel; af_ts[l1_aidx] <= l1_now;
      end
      out_valid      <= l1_vld;
      out_svc_hit    <= l1_hit;
      out_svc        <= l1_svc;
      out_ep         <= ep_sel;
      out_aff_hit    <= a_use;
      out_no_backend <= l1_hit && !ep_rdy[ep_at];
      out_dst        <= l1_hit ? ep_ip[ep_at] : l1_dst;
      out_dport      <= l1_hit ? ep_port[ep_at] : l1_dport;
    end
  end

endmodule
