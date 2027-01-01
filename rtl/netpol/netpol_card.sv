// "Cilium card" policy datapath: identity-based ingress policy verdicts at
// one packet header per clock.
//
// Each rule says: traffic to endpoints with identity dst_id is allowed from
// identity src_id (or from any identity when src_any=1) on port dport
// (0 = any port) and protocol proto (0 = any protocol). As in Cilium, an
// endpoint that is selected by at least one rule switches to default deny:
// only traffic matching one of its rules passes. An endpoint selected by no
// rule is in default allow.
//
// Pipeline (no back-pressure, one header per clock):
//   stage 1  register the header
//   stage 2  compare the header with all R rules in parallel
//   stage 3  priority-encode the first matching rule, register the verdict
//            and increment exactly one counter
// The verdict appears 3 clocks after the header is presented.
//
// Counters: index 0..R-1 count packets allowed by that rule (the lowest
// matching index is credited), index R counts default-deny drops, index R+1
// counts default-allow passes. cnt_data is the registered value of counter
// cnt_idx (one clock read latency). cnt_clear zeroes all counters.
// prog_valid writes one rule at prog_idx; it takes effect for headers that
// reach stage 2 on the next clock.
module netpol_card #(
    parameter int R  = 16,      // number of rules
    parameter int CW = 32,      // counter width
    localparam int IW = $clog2(R),
    localparam int CIW = $clog2(R + 2)
) (
    input  logic           clk,
    input  logic           rst,
    // packet header in
    input  logic           pkt_valid,
    input  logic [15:0]    pkt_src,
    input  logic [15:0]    pkt_dst,
    input  logic [15:0]    pkt_dport,
    input  logic [7:0]     pkt_proto,
    // verdict out
    output logic           v_valid,
    output logic           v_allow,
    output logic           v_selected,   // destination is selected by some rule
    output logic           v_hit,        // allowed by a rule (v_rule is valid)
    output logic [IW-1:0]  v_rule,
    // rule programming
    input  logic           prog_valid,
    input  logic [IW-1:0]  prog_idx,
    input  logic           prog_en,
    input  logic [15:0]    prog_dst,
    input  logic [15:0]    prog_src,
    input  logic           prog_src_any,
    input  logic [15:0]    prog_dport,
    input  logic [7:0]     prog_proto,
    // counters
    input  logic           cnt_clear,
    input  logic [CIW-1:0] cnt_idx,
    output logic [CW-1:0]  cnt_data
);
    localparam int NC = R + 2;

    logic          r_en    [R];
    logic [15:0]   r_dst   [R];
    logic [15:0]   r_src   [R];
    logic          r_any   [R];
    logic [15:0]   r_dport [R];
    logic [7:0]    r_proto [R];
    logic [CW-1:0] cnt     [NC];

    // stage 1
    logic        s1_valid;
    logic [15:0] s1_src, s1_dst, s1_dport;
    logic [7:0]  s1_proto;
    // stage 2
    logic         s2_valid;
    logic [R-1:0] s2_sel, s2_match;

    logic [R-1:0] sel_c, match_c;
    logic         found;
    logic [IW-1:0] first;

    always_comb begin
        for (int i = 0; i < R; i++) begin
            sel_c[i]   = r_en[i] && (r_dst[i] == s1_dst);
            match_c[i] = sel_c[i] && (r_any[i] || r_src[i] == s1_src) &&
                         (r_dport[i] == 16'd0 || r_dport[i] == s1_dport) &&
                         (r_proto[i] == 8'd0 || r_proto[i] == s1_proto);
        end
        found = 1'b0;
        first = '0;
        for (int i = R - 1; i >= 0; i--) begin
            if (s2_match[i]) begin
                found = 1'b1;
                first = IW'(i);
            end
        end
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            s1_valid <= 1'b0;
            s2_valid <= 1'b0;
            v_valid  <= 1'b0;
            v_allow  <= 1'b0; v_selected <= 1'b0; v_hit <= 1'b0; v_rule <= '0;
            cnt_data <= '0;
            for (int i = 0; i < R; i++) r_en[i] <= 1'b0;
            for (int i = 0; i < NC; i++) cnt[i] <= '0;
        end else begin
            // stage 1
            s1_valid <= pkt_valid;
            s1_src   <= pkt_src;
            s1_dst   <= pkt_dst;
            s1_dport <= pkt_dport;
            s1_proto <= pkt_proto;
            // stage 2
            s2_valid <= s1_valid;
            s2_sel   <= sel_c;
            s2_match <= match_c;
            // stage 3
            v_valid    <= s2_valid;
            v_selected <= |s2_sel;
            v_hit      <= found;
            v_rule     <= first;
            v_allow    <= found || !(|s2_sel);
            if (cnt_clear) begin
                for (int i = 0; i < NC; i++) cnt[i] <= '0;
            end else if (s2_valid) begin
                if (found)        cnt[CIW'(first)] <= cnt[CIW'(first)] + 1'b1;
                else if (|s2_sel) cnt[R]     <= cnt[R] + 1'b1;
                else              cnt[R + 1] <= cnt[R + 1] + 1'b1;
            end
            cnt_data <= (cnt_idx < CIW'(NC)) ? cnt[cnt_idx] : '0;
            // programming
            if (prog_valid) begin
                r_en[prog_idx]    <= prog_en;
                r_dst[prog_idx]   <= prog_dst;
                r_src[prog_idx]   <= prog_src;
                r_any[prog_idx]   <= prog_src_any;
                r_dport[prog_idx] <= prog_dport;
                r_proto[prog_idx] <= prog_proto;
            end
        end
    end
endmodule
