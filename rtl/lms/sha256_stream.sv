// Byte-stream front end of the SHA-256 core: accepts a message one byte per clock, does the FIPS 180-4
// padding itself (0x80, zeros, 64-bit length) and feeds 512-bit blocks to sha256_core.
//
// start (pulse) begins a new message. Bytes move on b_valid && b_ready; b_last marks the final byte of
// the message. blk pulses for every block handed to the core. done goes high when the digest of the finished message is on `digest` and stays high
// until the next start. A message of L bytes costs L + padding clocks plus 66 clocks per block.
module sha256_stream (
    input  logic         clk,
    input  logic         rst,
    input  logic         start,
    input  logic         b_valid,
    input  logic [7:0]   b_data,
    input  logic         b_last,
    output logic         b_ready,
    output logic [255:0] digest,
    output logic         done,
    output logic         blk        // one-clock pulse when a block enters the core
);
  typedef enum logic [2:0] {T_IDLE, T_ACC, T_PAD, T_SEND, T_WAIT} tstate_t;
  tstate_t st;

  logic [511:0] buff;
  logic [6:0]   cnt;        // bytes in the block buffer
  logic [60:0]  nbytes;     // message length in bytes
  logic         first;      // next block starts from the initial hash value
  logic         p80;        // the 0x80 byte has been appended
  logic         lenph;      // the length field has started
  logic         final_blk;  // the block being compressed is the last one
  logic         after_pad;  // return to padding after this block

  logic         c_valid, c_ready, c_dv;
  logic [255:0] c_digest;

  sha256_core u_core (
      .clk(clk), .rst(rst),
      .in_valid(c_valid), .in_ready(c_ready), .in_first(first), .in_block(buff),
      .digest(c_digest), .digest_valid(c_dv)
  );

  assign c_valid = (st == T_SEND);
  assign b_ready = (st == T_ACC);
  assign blk     = c_valid && c_ready;
  assign digest  = c_digest;

  logic [63:0] nbits;
  assign nbits = {nbytes, 3'b000};

  // byte appended during padding at buffer position cnt
  logic [7:0] pad_byte;
  logic       pad_len;
  always_comb begin
    pad_len  = p80 && (lenph || cnt == 7'd56);
    pad_byte = 8'h00;
    if (!p80) pad_byte = 8'h80;
    else if (pad_len) pad_byte = nbits[8'd63 - 8'(cnt[2:0]) * 8'd8 -: 8];
  end

  always_ff @(posedge clk) begin
    if (rst) begin
      st <= T_IDLE; buff <= '0; cnt <= '0; nbytes <= '0; first <= 1'b1;
      p80 <= 1'b0; lenph <= 1'b0; final_blk <= 1'b0; after_pad <= 1'b0; done <= 1'b0;
    end else begin
      if (start) begin
        st <= T_ACC; cnt <= '0; nbytes <= '0; first <= 1'b1;
        p80 <= 1'b0; lenph <= 1'b0; final_blk <= 1'b0; after_pad <= 1'b0; done <= 1'b0;
      end else begin
        case (st)
          T_ACC: if (b_valid) begin
            buff   <= {buff[503:0], b_data};
            cnt    <= cnt + 7'd1;
            nbytes <= nbytes + 61'd1;
            if (cnt == 7'd63) begin
              st <= T_SEND; final_blk <= 1'b0; after_pad <= b_last;
            end else if (b_last) begin
              st <= T_PAD;
            end
          end
          T_PAD: begin
            buff <= {buff[503:0], pad_byte};
            cnt  <= cnt + 7'd1;
            p80  <= 1'b1;
            if (pad_len) lenph <= 1'b1;
            if (cnt == 7'd63) begin
              st <= T_SEND; final_blk <= pad_len; after_pad <= !pad_len;
            end
          end
          T_SEND: if (c_ready) begin
            first <= 1'b0;
            st    <= T_WAIT;
          end
          T_WAIT: if (c_dv && c_ready) begin
            cnt <= '0;
            if (final_blk) begin st <= T_IDLE; done <= 1'b1; end
            else if (after_pad) st <= T_PAD;
            else st <= T_ACC;
          end
          default: ;
        endcase
      end
    end
  end
endmodule
