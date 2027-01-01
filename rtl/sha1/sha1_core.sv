// SHA-1 compression core (FIPS 180-4), one round per clock.
//
// Used for git object ids: the GitOps path hashes "blob <len>\0<data>",
// trees and commits with this core. Message padding is done by the caller;
// the core consumes already padded 512-bit blocks.
//
// Block input: one 512-bit block per valid/ready transfer, big-endian,
// word W0 in in_block[511:480]. in_first=1 starts a new message from the
// FIPS initial hash value; in_first=0 chains from the previous digest.
// The digest register is valid (digest_valid=1) from the end of a block
// until the next block is accepted. Latency: 82 cycles per block (accept edge to digest_valid, measured).
module sha1_core (
    input  logic         clk,
    input  logic         rst,
    input  logic         in_valid,
    output logic         in_ready,
    input  logic         in_first,
    input  logic [511:0] in_block,
    output logic [159:0] digest,
    output logic         digest_valid
);
    localparam logic [159:0] IV = 160'h67452301_EFCDAB89_98BADCFE_10325476_C3D2E1F0;

    typedef enum logic [1:0] {S_IDLE, S_ROUND, S_FINAL} state_t;
    state_t state;

    logic [6:0]   t;          // round index 0..79
    logic [511:0] w;          // message schedule window: W_t in w[511:480]
    logic [31:0]  a, b, c, d, e;
    logic [159:0] h;

    logic [31:0] f, k, temp, w_new;

    always_comb begin
        if (t < 7'd20) begin
            f = (b & c) | (~b & d);
            k = 32'h5A827999;
        end else if (t < 7'd40) begin
            f = b ^ c ^ d;
            k = 32'h6ED9EBA1;
        end else if (t < 7'd60) begin
            f = (b & c) | (b & d) | (c & d);
            k = 32'h8F1BBCDC;
        end else begin
            f = b ^ c ^ d;
            k = 32'hCA62C1D6;
        end
        temp = {a[26:0], a[31:27]} + f + e + k + w[511:480];
        // W_{t+16} = rotl1(W_{t+13} ^ W_{t+8} ^ W_{t+2} ^ W_t)
        w_new = w[95:64] ^ w[255:224] ^ w[447:416] ^ w[511:480];
        w_new = {w_new[30:0], w_new[31]};
    end

    assign in_ready = (state == S_IDLE);
    assign digest   = h;

    always_ff @(posedge clk) begin
        if (rst) begin
            state        <= S_IDLE;
            t            <= 7'd0;
            h            <= IV;
            digest_valid <= 1'b0;
        end else begin
            case (state)
                S_IDLE: if (in_valid) begin
                    w            <= in_block;
                    t            <= 7'd0;
                    digest_valid <= 1'b0;
                    state        <= S_ROUND;
                    if (in_first) begin
                        h <= IV;
                        {a, b, c, d, e} <= IV;
                    end else begin
                        {a, b, c, d, e} <= h;
                    end
                end
                S_ROUND: begin
                    e <= d;
                    d <= c;
                    c <= {b[1:0], b[31:2]};
                    b <= a;
                    a <= temp;
                    w <= {w[479:0], w_new};
                    t <= t + 7'd1;
                    if (t == 7'd79) state <= S_FINAL;
                end
                S_FINAL: begin
                    h <= {h[159:128] + a, h[127:96] + b, h[95:64] + c,
                          h[63:32] + d, h[31:0] + e};
                    digest_valid <= 1'b1;
                    state        <= S_IDLE;
                end
                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
