// CRC-32C (Castagnoli), reflected polynomial 0x82F63B78, 8 bytes per clock.
//
// PostgreSQL protects every WAL record with this checksum: XLogRecordAssemble
// runs COMP_CRC32C over the record data and then over the first 20 bytes of the
// 24-byte XLogRecord header (up to xl_crc), and FIN_CRC32C inverts the result
// (src/backend/access/transam/xloginsert.c, REL_19_0). Kafka record batches and
// SeaweedFS needles use the same polynomial, so this block is shared by the
// service cards.
//
// Stream interface: one beat carries 1..8 bytes, byte 0 in in_data[7:0].
// in_first starts a new checksum from 0xFFFFFFFF, in_last closes it. The block
// accepts a beat on every clock (in_ready is always 1). out_valid pulses for one
// clock after the last beat; out_crc holds the finished (inverted) CRC until the
// next message ends.
module crc32c (
    input  logic        clk,
    input  logic        rst,
    input  logic        in_valid,
    output logic        in_ready,
    input  logic        in_first,
    input  logic        in_last,
    input  logic [63:0] in_data,
    input  logic [3:0]  in_nbytes,   // 1..8
    output logic        out_valid,
    output logic [31:0] out_crc
);
    localparam logic [31:0] POLY = 32'h82F63B78;

    logic [31:0] crc_q, crc_start, crc_next;

    assign in_ready  = 1'b1;
    assign crc_start = in_first ? 32'hFFFFFFFF : crc_q;

    // Bit-serial reflected update unrolled over the 8 byte lanes; lanes at or
    // beyond in_nbytes pass the value through.
    always_comb begin
        logic [31:0] c;
        c = crc_start;
        for (int b = 0; b < 8; b++) begin
            if (4'(b) < in_nbytes) begin
                for (int i = 0; i < 8; i++) begin
                    if (c[0] ^ in_data[8 * b + i]) c = (c >> 1) ^ POLY;
                    else c = c >> 1;
                end
            end
        end
        crc_next = c;
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            crc_q     <= 32'hFFFFFFFF;
            out_valid <= 1'b0;
            out_crc   <= 32'd0;
        end else begin
            out_valid <= 1'b0;
            if (in_valid) begin
                crc_q <= crc_next;
                if (in_last) begin
                    out_valid <= 1'b1;
                    out_crc   <= ~crc_next;
                end
            end
        end
    end
endmodule
