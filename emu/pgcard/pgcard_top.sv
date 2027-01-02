// Emulator top of the PostgreSQL card datapath: page buffer SRAM (8 KB, filled
// by DMA one 64-bit word per clock), scan_filter with mvcc_vis, and crc32c.
// Only for Verilation in the emulator; the synthesizable blocks are in rtl/pgcard.
module pgcard_top #(
    parameter int NXIP  = 8,
    parameter int NTERM = 4
) (
    input  logic                 clk,
    input  logic                 rst,
    // DMA write port of the page buffer
    input  logic                 dma_we,
    input  logic [9:0]           dma_addr,
    input  logic [63:0]          dma_wdata,
    // scan configuration
    input  logic [31:0]          snap_xmin,
    input  logic [31:0]          snap_xmax,
    input  logic [NXIP*32-1:0]   snap_xip,
    input  logic [7:0]           snap_xcnt,
    input  logic                 snap_overflow,
    input  logic [31:0]          cur_xid,
    input  logic [31:0]          cur_cid,
    input  logic [2:0]           nterm,
    input  logic [NTERM*13-1:0]  term_off,
    input  logic [NTERM-1:0]     term_w8,
    input  logic [NTERM*3-1:0]   term_op,
    input  logic [NTERM*64-1:0]  term_val,
    input  logic                 start_valid,
    output logic                 start_ready,
    input  logic [15:0]          first_off,
    input  logic [15:0]          last_off,
    output logic                 out_valid,
    input  logic                 out_ready,
    output logic [15:0]          out_off,
    output logic [1:0]           out_kind,
    output logic [2:0]           out_res,
    output logic [31:0]          out_xid,
    output logic                 done,
    output logic [15:0]          done_ntup,
    output logic [15:0]          done_nout,
    // CRC-32C stream
    input  logic                 crc_valid,
    input  logic                 crc_first,
    input  logic                 crc_last,
    input  logic [63:0]          crc_data,
    input  logic [3:0]           crc_nbytes,
    output logic                 crc_out_valid,
    output logic [31:0]          crc_out
);
    logic [63:0] page [0:1023];
    logic        mem_re;
    logic [9:0]  mem_addr;
    logic [63:0] mem_rdata;
    logic        crc_ready_unused;

    always_ff @(posedge clk) begin
        if (dma_we) page[dma_addr] <= dma_wdata;
        if (mem_re) mem_rdata <= page[mem_addr];
    end

    scan_filter #(.NXIP(NXIP), .NTERM(NTERM)) u_scan (
        .clk(clk), .rst(rst), .mem_re(mem_re), .mem_addr(mem_addr), .mem_rdata(mem_rdata),
        .snap_xmin(snap_xmin), .snap_xmax(snap_xmax), .snap_xip(snap_xip), .snap_xcnt(snap_xcnt),
        .snap_overflow(snap_overflow), .cur_xid(cur_xid), .cur_cid(cur_cid),
        .nterm(nterm), .term_off(term_off), .term_w8(term_w8), .term_op(term_op), .term_val(term_val),
        .start_valid(start_valid), .start_ready(start_ready), .first_off(first_off), .last_off(last_off),
        .out_valid(out_valid), .out_ready(out_ready), .out_off(out_off), .out_kind(out_kind),
        .out_res(out_res), .out_xid(out_xid), .done(done), .done_ntup(done_ntup), .done_nout(done_nout));

    crc32c u_crc (
        .clk(clk), .rst(rst), .in_valid(crc_valid), .in_ready(crc_ready_unused), .in_first(crc_first),
        .in_last(crc_last), .in_data(crc_data), .in_nbytes(crc_nbytes), .out_valid(crc_out_valid),
        .out_crc(crc_out));
endmodule
