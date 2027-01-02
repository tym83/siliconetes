// Redis Cluster hash slot calculator: CRC16-XMODEM with {hashtag} extraction,
// 8 key bytes per clock.
//
// Valkey computes the slot of a key in keyHashSlot (src/cluster.c:58-79, tag
// 9.2.2): if the key has a '{' and a '}' somewhere to its right with at least
// one byte between them, only the bytes between the first '{' and the first
// '}' after it are hashed; otherwise the whole key is hashed. The slot is
// crc16(bytes) & 0x3FFF. The CRC is XMODEM (src/crc16.c:34-44): polynomial
// 0x1021, initial value 0, no reflection, no final xor, check value 0x31C3
// for "123456789".
//
// Because the hashtag decision depends on bytes that arrive later, the block
// keeps two CRCs while the key streams in: one over the whole key and one over
// the bytes after the first '{' up to the first '}'. On the last beat it picks
// one of them.
//
// Stream interface: one beat carries 0..8 bytes, byte 0 in in_data[7:0].
// in_first starts a new key, in_last closes it (a zero-length key is one beat
// with in_first = in_last = 1 and in_nbytes = 0). in_ready is always 1.
// out_valid pulses for one clock after the last beat; out_slot, out_crc (CRC of
// the hashed bytes) and out_tag (1 when the hashtag was used) hold until the
// next key ends.
module crc16_slot (
    input  logic        clk,
    input  logic        rst,
    input  logic        in_valid,
    output logic        in_ready,
    input  logic        in_first,
    input  logic        in_last,
    input  logic [63:0] in_data,
    input  logic [3:0]  in_nbytes,   // 0..8
    output logic        out_valid,
    output logic [13:0] out_slot,
    output logic [15:0] out_crc,
    output logic        out_tag
);
    localparam logic [15:0] POLY = 16'h1021;
    localparam logic [1:0]  T_SEEK = 2'd0, T_IN = 2'd1, T_DONE = 2'd2;

    logic [15:0] full_q, tagc_q;
    // not an FSM for Yosys: its next state depends on all 64 data bits, and
    // FSM extraction would enumerate them
    (* fsm_encoding = "none" *) logic [1:0] ts_q;   // hashtag scanner state
    logic        tne_q;       // at least one byte between '{' and '}'
    logic        tok_q;       // a closed, non-empty hashtag was found

    logic [15:0] full_n, tagc_n;
    logic [1:0]  ts_n;
    logic        tne_n, tok_n;

    assign in_ready = 1'b1;

    function automatic logic [15:0] crc_byte(input logic [15:0] c, input logic [7:0] b);
        logic [15:0] r;
        r = c ^ {b, 8'h00};
        for (int i = 0; i < 8; i++) r = (r << 1) ^ (POLY & {16{r[15]}});
        crc_byte = r;
    endfunction

    // Pass 1: the hashtag scanner over the lanes of this beat decides which
    // lanes belong to the tag. Pass 2 runs the two CRC chains over the lanes.
    logic [7:0] lane_on, lane_tag;
    always_comb begin
        logic [1:0] s;
        logic       ne, ok;
        s  = in_first ? T_SEEK : ts_q;
        ne = in_first ? 1'b0 : tne_q;
        ok = in_first ? 1'b0 : tok_q;
        lane_on  = 8'd0;
        lane_tag = 8'd0;
        for (int l = 0; l < 8; l++) begin
            if (4'(l) < in_nbytes) begin
                lane_on[l] = 1'b1;
                if (s == T_SEEK) begin
                    if (in_data[8 * l +: 8] == 8'h7B) s = T_IN;          // '{'
                end else if (s == T_IN) begin
                    if (in_data[8 * l +: 8] == 8'h7D) begin              // '}'
                        s  = T_DONE;
                        ok = ne;
                    end else begin
                        lane_tag[l] = 1'b1;
                        ne = 1'b1;
                    end
                end
            end
        end
        ts_n  = s;
        tne_n = ne;
        tok_n = ok;
    end

    always_comb begin
        logic [15:0] f, t;
        f = in_first ? 16'h0000 : full_q;
        t = in_first ? 16'h0000 : tagc_q;
        for (int l = 0; l < 8; l++) begin
            if (lane_on[l])  f = crc_byte(f, in_data[8 * l +: 8]);
            if (lane_tag[l]) t = crc_byte(t, in_data[8 * l +: 8]);
        end
        full_n = f;
        tagc_n = t;
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            full_q <= 16'h0000; tagc_q <= 16'h0000;
            ts_q <= T_SEEK; tne_q <= 1'b0; tok_q <= 1'b0;
            out_valid <= 1'b0; out_slot <= 14'd0; out_crc <= 16'd0; out_tag <= 1'b0;
        end else begin
            out_valid <= 1'b0;
            if (in_valid) begin
                full_q <= full_n; tagc_q <= tagc_n;
                ts_q <= ts_n; tne_q <= tne_n; tok_q <= tok_n;
                if (in_last) begin
                    out_valid <= 1'b1;
                    out_tag   <= tok_n;
                    out_crc   <= tok_n ? tagc_n : full_n;
                    out_slot  <= tok_n ? tagc_n[13:0] : full_n[13:0];
                end
            end
        end
    end
endmodule
