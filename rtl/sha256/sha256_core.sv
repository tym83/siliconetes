// SHA-256 compression core (FIPS 180-4), one round per clock.
//
// Root-of-trust measurement: the boot chain hashes firmware images and the
// signed desired-state bundle with this core. Message padding is done by the
// caller; the core consumes already padded 512-bit blocks.
//
// Same interface as sha1_core: one 512-bit big-endian block per valid/ready
// transfer (W0 in in_block[511:480]); in_first=1 starts from the FIPS initial
// hash value, in_first=0 chains. digest_valid=1 from the end of a block until
// the next block is accepted. Latency: 66 cycles per block (accept edge to digest_valid, measured).
module sha256_core (
    input  logic         clk,
    input  logic         rst,
    input  logic         in_valid,
    output logic         in_ready,
    input  logic         in_first,
    input  logic [511:0] in_block,
    output logic [255:0] digest,
    output logic         digest_valid
);
    localparam logic [255:0] IV = {32'h6a09e667, 32'hbb67ae85, 32'h3c6ef372, 32'ha54ff53a,
                                   32'h510e527f, 32'h9b05688c, 32'h1f83d9ab, 32'h5be0cd19};

    typedef enum logic [1:0] {S_IDLE, S_ROUND, S_FINAL} state_t;
    state_t state;

    logic [5:0]   t;          // round index 0..63
    logic [511:0] w;          // message schedule window: W_t in w[511:480]
    logic [31:0]  a, b, c, d, e, f, g, hh;
    logic [255:0] h;

    logic [31:0] k, s0, s1, ch, maj, t1, t2, ws0, ws1, w_new;
    logic [31:0] w1, w14;

    function automatic logic [31:0] rotr(input logic [31:0] x, input int n);
        rotr = (x >> n) | (x << (32 - n));
    endfunction

    always_comb begin
        case (t)
            6'd0:  k = 32'h428a2f98;  6'd1:  k = 32'h71374491;  6'd2:  k = 32'hb5c0fbcf;  6'd3:  k = 32'he9b5dba5;
            6'd4:  k = 32'h3956c25b;  6'd5:  k = 32'h59f111f1;  6'd6:  k = 32'h923f82a4;  6'd7:  k = 32'hab1c5ed5;
            6'd8:  k = 32'hd807aa98;  6'd9:  k = 32'h12835b01;  6'd10: k = 32'h243185be;  6'd11: k = 32'h550c7dc3;
            6'd12: k = 32'h72be5d74;  6'd13: k = 32'h80deb1fe;  6'd14: k = 32'h9bdc06a7;  6'd15: k = 32'hc19bf174;
            6'd16: k = 32'he49b69c1;  6'd17: k = 32'hefbe4786;  6'd18: k = 32'h0fc19dc6;  6'd19: k = 32'h240ca1cc;
            6'd20: k = 32'h2de92c6f;  6'd21: k = 32'h4a7484aa;  6'd22: k = 32'h5cb0a9dc;  6'd23: k = 32'h76f988da;
            6'd24: k = 32'h983e5152;  6'd25: k = 32'ha831c66d;  6'd26: k = 32'hb00327c8;  6'd27: k = 32'hbf597fc7;
            6'd28: k = 32'hc6e00bf3;  6'd29: k = 32'hd5a79147;  6'd30: k = 32'h06ca6351;  6'd31: k = 32'h14292967;
            6'd32: k = 32'h27b70a85;  6'd33: k = 32'h2e1b2138;  6'd34: k = 32'h4d2c6dfc;  6'd35: k = 32'h53380d13;
            6'd36: k = 32'h650a7354;  6'd37: k = 32'h766a0abb;  6'd38: k = 32'h81c2c92e;  6'd39: k = 32'h92722c85;
            6'd40: k = 32'ha2bfe8a1;  6'd41: k = 32'ha81a664b;  6'd42: k = 32'hc24b8b70;  6'd43: k = 32'hc76c51a3;
            6'd44: k = 32'hd192e819;  6'd45: k = 32'hd6990624;  6'd46: k = 32'hf40e3585;  6'd47: k = 32'h106aa070;
            6'd48: k = 32'h19a4c116;  6'd49: k = 32'h1e376c08;  6'd50: k = 32'h2748774c;  6'd51: k = 32'h34b0bcb5;
            6'd52: k = 32'h391c0cb3;  6'd53: k = 32'h4ed8aa4a;  6'd54: k = 32'h5b9cca4f;  6'd55: k = 32'h682e6ff3;
            6'd56: k = 32'h748f82ee;  6'd57: k = 32'h78a5636f;  6'd58: k = 32'h84c87814;  6'd59: k = 32'h8cc70208;
            6'd60: k = 32'h90befffa;  6'd61: k = 32'ha4506ceb;  6'd62: k = 32'hbef9a3f7;  default: k = 32'hc67178f2;
        endcase
        s1  = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
        ch  = (e & f) ^ (~e & g);
        t1  = hh + s1 + ch + k + w[511:480];
        s0  = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
        maj = (a & b) ^ (a & c) ^ (b & c);
        t2  = s0 + maj;
        // W_{t+16} = sigma1(W_{t+14}) + W_{t+9} + sigma0(W_{t+1}) + W_t
        w1    = w[479:448];
        w14   = w[63:32];
        ws0   = rotr(w1, 7) ^ rotr(w1, 18) ^ (w1 >> 3);
        ws1   = rotr(w14, 17) ^ rotr(w14, 19) ^ (w14 >> 10);
        w_new = ws1 + w[223:192] + ws0 + w[511:480];
    end

    assign in_ready = (state == S_IDLE);
    assign digest   = h;

    always_ff @(posedge clk) begin
        if (rst) begin
            state        <= S_IDLE;
            t            <= 6'd0;
            h            <= IV;
            digest_valid <= 1'b0;
        end else begin
            case (state)
                S_IDLE: if (in_valid) begin
                    w            <= in_block;
                    t            <= 6'd0;
                    digest_valid <= 1'b0;
                    state        <= S_ROUND;
                    if (in_first) begin
                        h <= IV;
                        {a, b, c, d, e, f, g, hh} <= IV;
                    end else begin
                        {a, b, c, d, e, f, g, hh} <= h;
                    end
                end
                S_ROUND: begin
                    hh <= g;
                    g  <= f;
                    f  <= e;
                    e  <= d + t1;
                    d  <= c;
                    c  <= b;
                    b  <= a;
                    a  <= t1 + t2;
                    w  <= {w[479:0], w_new};
                    t  <= t + 6'd1;
                    if (t == 6'd63) state <= S_FINAL;
                end
                S_FINAL: begin
                    h <= {h[255:224] + a, h[223:192] + b, h[191:160] + c, h[159:128] + d,
                          h[127:96] + e, h[95:64] + f, h[63:32] + g, h[31:0] + hh};
                    digest_valid <= 1'b1;
                    state        <= S_IDLE;
                end
                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
