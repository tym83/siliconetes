// Emulator top of the Valkey card datapath: kv_probe with its three SRAMs
// (slot table, key heap, key buffer) and crc16_slot on its own key stream.
// Only for Verilation in the emulator; the synthesizable blocks are in
// rtl/kvcard. The emulator sizes: 2^18 slots, 2^20 x 64-bit key heap (8 MiB),
// keys up to 4096 bytes. The key heap has a second read port (hr_*) through
// which the card firmware model reads key bytes for SCAN and KEYS; on silicon
// this is the same SRAM port, used while the probe engine is idle.
module kvcard_top #(
    parameter int SLOT_AW = 18,
    parameter int KEY_AW  = 20,
    parameter int KBUF_AW = 9,
    parameter int KLEN_W  = KBUF_AW + 4,
    parameter int SLOT_W  = 10 + KLEN_W + KEY_AW + 1 + 64 + 48
) (
    input  logic                 clk,
    input  logic                 rst,
    input  logic [31:0]          seed,
    input  logic                 cmd_valid,
    output logic                 cmd_ready,
    input  logic [2:0]           cmd_op,
    input  logic [2:0]           cmd_flags,
    input  logic [63:0]          cmd_val,
    input  logic                 cmd_isint,
    input  logic [47:0]          cmd_exp,
    input  logic [47:0]          cmd_now,
    input  logic [KEY_AW-1:0]    cmd_kptr,
    input  logic [SLOT_AW-1:0]   cmd_cursor,
    input  logic [SLOT_AW:0]     cmd_count,
    input  logic                 key_valid,
    output logic                 key_ready,
    input  logic [63:0]          key_data,
    input  logic [3:0]           key_nbytes,
    input  logic                 key_last,
    output logic                 res_valid,
    input  logic                 res_ready,
    output logic [3:0]           res_status,
    output logic                 res_found,
    output logic                 res_expired,
    output logic                 res_newkey,
    output logic                 res_last,
    output logic [SLOT_AW-1:0]   res_slot,
    output logic [63:0]          res_val,
    output logic                 res_isint,
    output logic [47:0]          res_exp,
    output logic [KEY_AW-1:0]    res_kptr,
    output logic [KLEN_W-1:0]    res_klen,
    output logic [SLOT_AW:0]     res_probes,
    output logic [SLOT_AW:0]     live,
    output logic [SLOT_AW:0]     tombs,
    // key heap read port of the firmware model
    input  logic                 hr_re,
    input  logic [KEY_AW-1:0]    hr_addr,
    output logic [63:0]          hr_data,
    // hash slot stream
    input  logic                 hs_valid,
    input  logic                 hs_first,
    input  logic                 hs_last,
    input  logic [63:0]          hs_data,
    input  logic [3:0]           hs_nbytes,
    output logic                 hs_out_valid,
    output logic [13:0]          hs_slot,
    output logic [15:0]          hs_crc,
    output logic                 hs_tag
);
    logic [SLOT_W-1:0] slots [0:(1<<SLOT_AW)-1];
    logic [63:0]       heap  [0:(1<<KEY_AW)-1];
    logic [63:0]       kbuf  [0:(1<<KBUF_AW)-1];

    logic st_re, st_we, kh_re, kh_we, kb_we, kb_re, hs_ready_unused;
    logic [SLOT_AW-1:0] st_addr;
    logic [SLOT_W-1:0]  st_wdata, st_rdata;
    logic [KEY_AW-1:0]  kh_addr;
    logic [63:0]        kh_wdata, kh_rdata, kb_wdata, kb_rdata;
    logic [KBUF_AW-1:0] kb_waddr, kb_raddr;

    always_ff @(posedge clk) begin
        if (st_we) slots[st_addr] <= st_wdata;
        if (st_re) st_rdata <= slots[st_addr];
        if (kh_we) heap[kh_addr] <= kh_wdata;
        if (kh_re) kh_rdata <= heap[kh_addr];
        if (hr_re) hr_data <= heap[hr_addr];
        if (kb_we) kbuf[kb_waddr] <= kb_wdata;
        if (kb_re) kb_rdata <= kbuf[kb_raddr];
    end

    kv_probe #(.SLOT_AW(SLOT_AW), .KEY_AW(KEY_AW), .KBUF_AW(KBUF_AW), .KLEN_W(KLEN_W), .SLOT_W(SLOT_W)) u_probe (
        .clk(clk), .rst(rst), .seed(seed),
        .cmd_valid(cmd_valid), .cmd_ready(cmd_ready), .cmd_op(cmd_op), .cmd_flags(cmd_flags),
        .cmd_val(cmd_val), .cmd_isint(cmd_isint), .cmd_exp(cmd_exp), .cmd_now(cmd_now), .cmd_kptr(cmd_kptr),
        .cmd_cursor(cmd_cursor), .cmd_count(cmd_count),
        .key_valid(key_valid), .key_ready(key_ready), .key_data(key_data), .key_nbytes(key_nbytes), .key_last(key_last),
        .res_valid(res_valid), .res_ready(res_ready), .res_status(res_status), .res_found(res_found),
        .res_expired(res_expired), .res_newkey(res_newkey), .res_last(res_last), .res_slot(res_slot),
        .res_val(res_val), .res_isint(res_isint), .res_exp(res_exp), .res_kptr(res_kptr), .res_klen(res_klen),
        .res_probes(res_probes), .live(live), .tombs(tombs),
        .st_re(st_re), .st_we(st_we), .st_addr(st_addr), .st_wdata(st_wdata), .st_rdata(st_rdata),
        .kh_re(kh_re), .kh_we(kh_we), .kh_addr(kh_addr), .kh_wdata(kh_wdata), .kh_rdata(kh_rdata),
        .kb_we(kb_we), .kb_waddr(kb_waddr), .kb_wdata(kb_wdata), .kb_re(kb_re), .kb_raddr(kb_raddr), .kb_rdata(kb_rdata));

    crc16_slot u_slot (
        .clk(clk), .rst(rst), .in_valid(hs_valid), .in_ready(hs_ready_unused), .in_first(hs_first),
        .in_last(hs_last), .in_data(hs_data), .in_nbytes(hs_nbytes), .out_valid(hs_out_valid),
        .out_slot(hs_slot), .out_crc(hs_crc), .out_tag(hs_tag));
endmodule
