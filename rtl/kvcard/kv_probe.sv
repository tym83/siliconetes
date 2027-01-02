// Key-value probe engine of the Valkey card: an open-addressing hash table
// over SRAM with linear probing, byte-exact key compare, lazy expiry and
// in-place integer values.
//
// Valkey 9.2.2 keeps its keyspace in src/hashtable.c, "a hash table with
// cache-line sized buckets" whose entries carry 8-bit hash tags next to the
// presence bits (hashtable.c:10-14, 168-171, 299-307). This block keeps the
// same idea in a form that suits SRAM: one slot record per table entry with an
// 8-bit tag, the key length and a pointer to the key bytes, so that a probe
// only touches the key heap when tag and length already match. Keys are
// hashed with CRC-32C (polynomial 0x82F63B78, the same as rtl/pgcard/crc32c)
// started from a per-card seed, so the table layout differs between cards.
//
// Slot record (one word of the slot SRAM, LSB first):
//   st[1:0]    0 empty, 1 used, 2 tombstone
//   tag[7:0]   hash bits 31:24
//   klen       key length in bytes
//   kptr       word address of the key bytes in the key heap
//   isint      1 when val holds a signed 64-bit integer (Valkey's
//              OBJ_ENCODING_INT), 0 when it holds a firmware value handle
//   val[63:0]  integer or value handle
//   exp[47:0]  absolute expiry in milliseconds, 0 = no expiry
//
// Memories outside the block (one clock read latency each):
//   slot SRAM  2^SLOT_AW records, one port (st_*)
//   key heap   2^KEY_AW x 64 bit, one port (kh_*); the firmware allocates
//              key space and passes the word address with the command
//   key buffer 2^KBUF_AW x 64 bit, written by the key stream, read by the
//              compare and copy steps (kb_*)
//
// Commands (cmd_op). Key commands are followed by the key stream, byte 0 in
// key_data[7:0], closed by key_last. Every beat but the last carries 8 bytes,
// so beat i is word i of the key; the last beat carries 0..8 bytes.
//   0 GET     lookup
//   1 SET     flags NX (bit 0), XX (bit 1), KEEPTTL (bit 2); writes
//             isint/val and exp (kept with KEEPTTL on a present key)
//   2 DEL     delete
//   3 INCR    add cmd_val to an integer value; an absent key starts at 0
//   4 EXPIRE  set exp of a present key to cmd_exp (0 removes the expiry)
//   5 SCAN    walk cmd_count slots from cmd_cursor, one result per live key
//   6 FLUSH   empty the table
// A key whose exp is not 0 and not later than cmd_now is expired: every key
// command that finds it turns its slot into a tombstone (lazy expiry, as
// expireIfNeeded in src/db.c) and reports it, so the firmware can free the
// value and the key space. SCAN reaps expired keys on its way (active expiry).
//
// Result statuses (res_status):
//   0 MISS      1 HIT       2 EXPIRED   3 INSERTED  4 UPDATED   5 NOP
//   6 FULL      7 NOTINT    8 OVERFLOW  9 ENTRY    10 END      11 TOOLONG
// res_found: a slot held this key (present or expired); res_expired: it was
// expired; res_newkey: the engine wrote a new slot and copied the key into the
// heap at cmd_kptr (otherwise the firmware gets its allocation back).
// res_val/res_isint/res_exp/res_kptr/res_klen describe the entry before the
// command, except for an INCR of a present key, where res_val is the sum.
// res_probes counts slot reads. SCAN emits ENTRY or EXPIRED per used slot and
// ends with END, res_last = 1 and the next cursor in res_slot (0 at the end
// of the table). FLUSH ends with END.
module kv_probe #(
    parameter int SLOT_AW = 8,
    parameter int KEY_AW  = 10,
    parameter int KBUF_AW = 6,
    parameter int KLEN_W  = KBUF_AW + 4,
    parameter int SLOT_W  = 10 + KLEN_W + KEY_AW + 1 + 64 + 48
) (
    input  logic                 clk,
    input  logic                 rst,
    input  logic [31:0]          seed,
    // command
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
    // key stream
    input  logic                 key_valid,
    output logic                 key_ready,
    input  logic [63:0]          key_data,
    input  logic [3:0]           key_nbytes,
    input  logic                 key_last,
    // result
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
    // table occupancy
    output logic [SLOT_AW:0]     live,
    output logic [SLOT_AW:0]     tombs,
    // slot SRAM
    output logic                 st_re,
    output logic                 st_we,
    output logic [SLOT_AW-1:0]   st_addr,
    output logic [SLOT_W-1:0]    st_wdata,
    input  logic [SLOT_W-1:0]    st_rdata,
    // key heap
    output logic                 kh_re,
    output logic                 kh_we,
    output logic [KEY_AW-1:0]    kh_addr,
    output logic [63:0]          kh_wdata,
    input  logic [63:0]          kh_rdata,
    // key buffer
    output logic                 kb_we,
    output logic [KBUF_AW-1:0]   kb_waddr,
    output logic [63:0]          kb_wdata,
    output logic                 kb_re,
    output logic [KBUF_AW-1:0]   kb_raddr,
    input  logic [63:0]          kb_rdata
);
    // record field offsets
    localparam int O_TAG  = 2;
    localparam int O_KLEN = 10;
    localparam int O_KPTR = O_KLEN + KLEN_W;
    localparam int O_INT  = O_KPTR + KEY_AW;
    localparam int O_VAL  = O_INT + 1;
    localparam int O_EXP  = O_VAL + 64;

    localparam logic [1:0] ST_EMPTY = 2'd0, ST_USED = 2'd1, ST_TOMB = 2'd2;

    localparam logic [2:0] OP_GET = 3'd0, OP_SET = 3'd1, OP_DEL = 3'd2, OP_INCR = 3'd3,
                           OP_EXPIRE = 3'd4, OP_SCAN = 3'd5, OP_FLUSH = 3'd6;

    localparam logic [3:0] R_MISS = 4'd0, R_HIT = 4'd1, R_EXPIRED = 4'd2, R_INSERTED = 4'd3,
                           R_UPDATED = 4'd4, R_NOP = 4'd5, R_FULL = 4'd6, R_NOTINT = 4'd7,
                           R_OVERFLOW = 4'd8, R_ENTRY = 4'd9, R_END = 4'd10, R_TOOLONG = 4'd11;

    localparam logic [SLOT_AW:0] NSLOTS = {1'b1, {SLOT_AW{1'b0}}};
    localparam int KBUF_BYTES = 8 << KBUF_AW;
    localparam logic [31:0] POLY = 32'h82F63B78;

    typedef enum logic [3:0] {
        S_IDLE, S_KEY, S_HASH, S_PCHK, S_CMP, S_DECIDE, S_COPY, S_RES,
        S_SRD, S_SCHK, S_SEMIT, S_FLUSH
    } state_t;
    state_t state;

    // latched command
    logic [2:0]          op;
    logic                f_nx, f_xx, f_keepttl;
    logic [63:0]         c_val;
    logic                c_isint;
    logic [47:0]         c_exp, c_now;
    logic [KEY_AW-1:0]   c_kptr;
    logic [SLOT_AW:0]    c_count;

    // key
    logic [31:0]         hash;
    logic [KLEN_W:0]     klen;       // one extra bit detects keys longer than the buffer
    logic [KBUF_AW:0]    widx;
    logic                toolong;

    // probe
    logic [SLOT_AW-1:0]  idx, tomb_idx;
    logic                tomb_seen, empty_seen, hit;
    logic [SLOT_AW:0]    probes;
    logic [SLOT_W-1:0]   cur;
    logic [KBUF_AW-1:0]  j;
    logic [SLOT_AW:0]    nscan;

    // fields of the latched record and of the record on the read port
    logic [1:0]          rd_st;
    logic [7:0]          cur_tag, rd_tag;
    logic [KLEN_W-1:0]   cur_klen, rd_klen;
    logic [KEY_AW-1:0]   cur_kptr, rd_kptr;
    logic                cur_isint, rd_isint;
    logic [63:0]         cur_val, rd_val;
    logic [47:0]         cur_exp, rd_exp;
    assign cur_tag   = cur[O_TAG +: 8];
    assign cur_klen  = cur[O_KLEN +: KLEN_W];
    assign cur_kptr  = cur[O_KPTR +: KEY_AW];
    assign cur_isint = cur[O_INT];
    assign cur_val   = cur[O_VAL +: 64];
    assign cur_exp   = cur[O_EXP +: 48];
    assign rd_st     = st_rdata[1:0];
    assign rd_tag    = st_rdata[O_TAG +: 8];
    assign rd_klen   = st_rdata[O_KLEN +: KLEN_W];
    assign rd_kptr   = st_rdata[O_KPTR +: KEY_AW];
    assign rd_isint  = st_rdata[O_INT];
    assign rd_val    = st_rdata[O_VAL +: 64];
    assign rd_exp    = st_rdata[O_EXP +: 48];

    function automatic logic [SLOT_W-1:0] rec(input logic [7:0] tg, input logic [KLEN_W-1:0] kl,
                                              input logic [KEY_AW-1:0] kp, input logic ii,
                                              input logic [63:0] v, input logic [47:0] e);
        logic [SLOT_W-1:0] r;
        r = '0;
        r[1:0] = ST_USED;
        r[O_TAG +: 8] = tg;
        r[O_KLEN +: KLEN_W] = kl;
        r[O_KPTR +: KEY_AW] = kp;
        r[O_INT] = ii;
        r[O_VAL +: 64] = v;
        r[O_EXP +: 48] = e;
        rec = r;
    endfunction

    function automatic logic [SLOT_W-1:0] tomb_rec();
        logic [SLOT_W-1:0] r;
        r = '0;
        r[1:0] = ST_TOMB;
        tomb_rec = r;
    endfunction

    // key words in the buffer: ceil(klen / 8)
    logic [KLEN_W-1:0] klen_k;
    logic [KBUF_AW:0]  nw;
    /* verilator lint_off UNUSEDSIGNAL */
    logic [KLEN_W:0]   nw_full;
    /* verilator lint_on UNUSEDSIGNAL */
    assign klen_k  = klen[KLEN_W-1:0];
    assign nw_full = (klen + 7) >> 3;
    assign nw      = nw_full[KBUF_AW:0];

    // CRC-32C of the incoming beat and the byte mask of the beat
    logic [31:0] hash_n;
    logic [63:0] beat_mask;
    always_comb begin
        logic [31:0] c;
        c = (state == S_IDLE) ? seed : hash;
        beat_mask = '0;
        for (int b = 0; b < 8; b++) begin
            if (4'(b) < key_nbytes) begin
                beat_mask[8 * b +: 8] = 8'hFF;
                for (int i = 0; i < 8; i++) begin
                    if (c[0] ^ key_data[8 * b + i]) c = (c >> 1) ^ POLY;
                    else c = c >> 1;
                end
            end
        end
        hash_n = c;
    end

    // expiry checks
    logic cur_expired, rd_expired;
    assign cur_expired = (cur_exp != 48'd0) && (cur_exp <= c_now);
    assign rd_expired  = (rd_exp != 48'd0) && (rd_exp <= c_now);

    // probe decisions on the record that the slot SRAM returns this clock
    logic rd_match, last_probe;
    assign rd_match   = (rd_st == ST_USED) && (rd_tag == hash[31:24]) && (rd_klen == klen_k);
    assign last_probe = (probes >= NSLOTS);

    // INCR
    logic signed [63:0] sum, a_s, b_s;
    logic               ovf;
    assign a_s = cur_val;
    assign b_s = c_val;
    assign sum = a_s + b_s;
    assign ovf = (a_s[63] == b_s[63]) && (sum[63] != a_s[63]);

    logic present, exp_hit, ins_ok;
    logic [SLOT_AW-1:0] ins_idx;
    assign present = hit && !cur_expired;
    assign exp_hit = hit && cur_expired;
    // a miss can insert at the first tombstone on the probe path, or at the
    // empty slot that ended the probe (idx)
    assign ins_ok  = tomb_seen || empty_seen;
    assign ins_idx = tomb_seen ? tomb_idx : idx;

    // SRAM port control and the copy
    logic copy_pend;
    logic [KBUF_AW-1:0] cj;
    always_comb begin
        st_re = 1'b0; st_we = 1'b0; st_addr = idx; st_wdata = '0;
        kh_re = 1'b0; kh_we = 1'b0; kh_addr = '0; kh_wdata = kb_rdata;
        kb_re = 1'b0; kb_raddr = '0;
        kb_we = 1'b0; kb_waddr = widx[KBUF_AW-1:0]; kb_wdata = key_data & beat_mask;
        case (state)
            S_KEY: if (key_valid && !widx[KBUF_AW]) kb_we = 1'b1;
            S_HASH: if (!toolong) begin st_re = 1'b1; st_addr = hash[SLOT_AW-1:0]; end
            S_PCHK: begin
                if (rd_match && klen_k != '0) begin
                    kb_re = 1'b1; kb_raddr = '0;
                    kh_re = 1'b1; kh_addr = rd_kptr;
                end else if (rd_st != ST_EMPTY && !rd_match && !last_probe) begin
                    st_re = 1'b1; st_addr = idx + 1'b1;
                end
            end
            S_CMP: begin
                if (kb_rdata != kh_rdata) begin
                    if (!last_probe) begin st_re = 1'b1; st_addr = idx + 1'b1; end
                end else begin
                    kb_re = 1'b1; kb_raddr = j + 1'b1;
                    kh_re = 1'b1; kh_addr = cur_kptr + KEY_AW'(j) + 1'b1;
                end
            end
            S_DECIDE: begin
                kb_re = 1'b1; kb_raddr = '0;       // first word for a possible copy
                case (op)
                    OP_GET, OP_DEL: if (hit && (op == OP_DEL || cur_expired)) begin
                        st_we = 1'b1; st_wdata = tomb_rec();
                    end
                    OP_EXPIRE: if (hit) begin
                        st_we = 1'b1;
                        st_wdata = cur_expired ? tomb_rec()
                                 : rec(cur_tag, cur_klen, cur_kptr, cur_isint, cur_val, c_exp);
                    end
                    OP_SET: begin
                        if (present) begin
                            if (!f_nx) begin
                                st_we = 1'b1;
                                st_wdata = rec(cur_tag, cur_klen, cur_kptr, c_isint, c_val,
                                               f_keepttl ? cur_exp : c_exp);
                            end
                        end else if (exp_hit) begin
                            st_we = 1'b1;
                            st_wdata = f_xx ? tomb_rec() : rec(cur_tag, cur_klen, cur_kptr, c_isint, c_val, c_exp);
                        end else if (!f_xx && ins_ok) begin
                            st_we = 1'b1; st_addr = ins_idx;
                            st_wdata = rec(hash[31:24], klen_k, c_kptr, c_isint, c_val, c_exp);
                        end
                    end
                    OP_INCR: begin
                        if (present) begin
                            if (cur_isint && !ovf) begin
                                st_we = 1'b1;
                                st_wdata = rec(cur_tag, cur_klen, cur_kptr, 1'b1, sum, cur_exp);
                            end
                        end else if (exp_hit) begin
                            st_we = 1'b1;
                            st_wdata = rec(cur_tag, cur_klen, cur_kptr, 1'b1, c_val, 48'd0);
                        end else if (ins_ok) begin
                            st_we = 1'b1; st_addr = ins_idx;
                            st_wdata = rec(hash[31:24], klen_k, c_kptr, 1'b1, c_val, 48'd0);
                        end
                    end
                    default: ;
                endcase
            end
            S_COPY: begin
                if (copy_pend) begin
                    kh_we = 1'b1; kh_addr = c_kptr + KEY_AW'(cj); kh_wdata = kb_rdata;
                end
                kb_re = 1'b1; kb_raddr = cj + 1'b1;
            end
            S_SRD: begin st_re = 1'b1; st_addr = idx; end
            S_SCHK: begin
                if (rd_st == ST_USED && rd_expired) begin
                    st_we = 1'b1; st_wdata = tomb_rec();
                end else if (rd_st != ST_USED && idx != {SLOT_AW{1'b1}} && nscan + 1'b1 < c_count) begin
                    st_re = 1'b1; st_addr = idx + 1'b1;
                end
            end
            S_FLUSH: begin st_we = 1'b1; st_wdata = '0; end
            default: ;
        endcase
    end

    assign cmd_ready = (state == S_IDLE);
    assign key_ready = (state == S_KEY);
    assign res_valid = (state == S_RES) || (state == S_SEMIT);

    always_ff @(posedge clk) begin
        if (rst) begin
            state <= S_IDLE;
            op <= OP_GET; f_nx <= 1'b0; f_xx <= 1'b0; f_keepttl <= 1'b0;
            c_val <= '0; c_isint <= 1'b0; c_exp <= '0; c_now <= '0; c_kptr <= '0; c_count <= '0;
            hash <= '0; klen <= '0; widx <= '0; toolong <= 1'b0;
            idx <= '0; tomb_idx <= '0; tomb_seen <= 1'b0; empty_seen <= 1'b0; hit <= 1'b0; probes <= '0;
            cur <= '0; j <= '0; nscan <= '0; copy_pend <= 1'b0; cj <= '0;
            res_status <= R_MISS; res_found <= 1'b0; res_expired <= 1'b0; res_newkey <= 1'b0;
            res_last <= 1'b0; res_slot <= '0; res_val <= '0; res_isint <= 1'b0; res_exp <= '0;
            res_kptr <= '0; res_klen <= '0; res_probes <= '0;
            live <= '0; tombs <= '0;
        end else begin
            case (state)
                S_IDLE: if (cmd_valid) begin
                    op <= cmd_op;
                    f_nx <= cmd_flags[0]; f_xx <= cmd_flags[1]; f_keepttl <= cmd_flags[2];
                    c_val <= cmd_val; c_isint <= cmd_isint; c_exp <= cmd_exp; c_now <= cmd_now;
                    c_kptr <= cmd_kptr; c_count <= cmd_count;
                    hash <= seed; klen <= '0; widx <= '0; toolong <= 1'b0;
                    tomb_seen <= 1'b0; empty_seen <= 1'b0; hit <= 1'b0; probes <= '0; cur <= '0;
                    res_found <= 1'b0; res_expired <= 1'b0; res_newkey <= 1'b0; res_last <= 1'b0;
                    res_val <= '0; res_isint <= 1'b0; res_exp <= '0; res_kptr <= '0; res_klen <= '0;
                    res_probes <= '0; res_slot <= '0;
                    idx <= '0; nscan <= '0;
                    case (cmd_op)
                        OP_SCAN: begin idx <= cmd_cursor; state <= S_SRD; end
                        OP_FLUSH: state <= S_FLUSH;
                        default: state <= S_KEY;
                    endcase
                end
                S_KEY: if (key_valid) begin
                    hash <= hash_n;
                    klen <= klen + (KLEN_W + 1)'(key_nbytes);
                    if (!widx[KBUF_AW]) widx <= widx + 1'b1;
                    if (klen + (KLEN_W + 1)'(key_nbytes) > (KLEN_W + 1)'(KBUF_BYTES)) toolong <= 1'b1;
                    if (key_last) state <= S_HASH;
                end
                S_HASH: begin
                    if (toolong) begin
                        res_status <= R_TOOLONG; state <= S_RES;
                    end else begin
                        idx <= hash[SLOT_AW-1:0];
                        probes <= {{SLOT_AW{1'b0}}, 1'b1};
                        state <= S_PCHK;
                    end
                end
                S_PCHK: begin
                    cur <= st_rdata;
                    if (rd_st == ST_EMPTY) begin
                        empty_seen <= 1'b1;
                        state <= S_DECIDE;                       // miss, idx is a free slot
                    end else if (rd_match) begin
                        j <= '0;
                        if (klen_k == '0) begin hit <= 1'b1; state <= S_DECIDE; end
                        else state <= S_CMP;
                    end else begin
                        if (rd_st == ST_TOMB && !tomb_seen) begin tomb_seen <= 1'b1; tomb_idx <= idx; end
                        if (last_probe) begin
                            state <= S_DECIDE;             // walked the whole table
                        end else begin
                            idx <= idx + 1'b1;
                            probes <= probes + 1'b1;
                        end
                    end
                end
                S_CMP: begin
                    if (kb_rdata != kh_rdata) begin
                        if (last_probe) begin
                            state <= S_DECIDE;
                        end else begin
                            idx <= idx + 1'b1;
                            probes <= probes + 1'b1;
                            state <= S_PCHK;
                        end
                    end else if ({1'b0, j} + 1'b1 >= nw) begin
                        hit <= 1'b1;
                        state <= S_DECIDE;
                    end else begin
                        j <= j + 1'b1;
                    end
                end
                S_DECIDE: begin
                    res_probes <= probes;
                    res_found <= hit;
                    res_expired <= hit && cur_expired;
                    res_slot <= hit ? idx : ins_idx;
                    if (hit) begin
                        res_val <= cur_val; res_isint <= cur_isint; res_exp <= cur_exp;
                        res_kptr <= cur_kptr; res_klen <= cur_klen;
                    end else begin
                        res_kptr <= c_kptr; res_klen <= klen_k;
                    end
                    state <= S_RES;
                    case (op)
                        OP_GET: begin
                            if (present) res_status <= R_HIT;
                            else if (exp_hit) begin
                                res_status <= R_EXPIRED; live <= live - 1'b1; tombs <= tombs + 1'b1;
                            end else res_status <= R_MISS;
                        end
                        OP_DEL, OP_EXPIRE: begin
                            if (present) begin
                                res_status <= R_HIT;
                                if (op == OP_DEL) begin live <= live - 1'b1; tombs <= tombs + 1'b1; end
                            end else if (exp_hit) begin
                                res_status <= R_EXPIRED; live <= live - 1'b1; tombs <= tombs + 1'b1;
                            end else res_status <= R_MISS;
                        end
                        OP_SET: begin
                            if (present) res_status <= f_nx ? R_NOP : R_UPDATED;
                            else if (exp_hit) begin
                                if (f_xx) begin
                                    res_status <= R_NOP; live <= live - 1'b1; tombs <= tombs + 1'b1;
                                end else res_status <= R_INSERTED;
                            end else if (f_xx) res_status <= R_NOP;
                            else if (!ins_ok) res_status <= R_FULL;
                            else begin
                                res_status <= R_INSERTED; res_newkey <= 1'b1;
                                live <= live + 1'b1;
                                if (tomb_seen) tombs <= tombs - 1'b1;
                                if (klen_k != '0) begin state <= S_COPY; cj <= '0; copy_pend <= 1'b1; end
                            end
                        end
                        OP_INCR: begin
                            if (present) begin
                                if (!cur_isint) res_status <= R_NOTINT;
                                else if (ovf) res_status <= R_OVERFLOW;
                                else begin res_status <= R_UPDATED; res_val <= sum; end
                            end else if (exp_hit) res_status <= R_INSERTED;
                            else if (!ins_ok) res_status <= R_FULL;
                            else begin
                                res_status <= R_INSERTED; res_newkey <= 1'b1;
                                live <= live + 1'b1;
                                if (tomb_seen) tombs <= tombs - 1'b1;
                                if (klen_k != '0) begin state <= S_COPY; cj <= '0; copy_pend <= 1'b1; end
                            end
                        end
                        default: res_status <= R_MISS;
                    endcase
                end
                S_COPY: begin
                    if ({1'b0, cj} + 1'b1 >= nw) begin
                        copy_pend <= 1'b0;
                        state <= S_RES;
                    end else cj <= cj + 1'b1;
                end
                S_RES: if (res_ready) state <= S_IDLE;
                S_SRD: state <= S_SCHK;
                S_SCHK: begin
                    if (rd_st == ST_USED) begin
                        res_status <= rd_expired ? R_EXPIRED : R_ENTRY;
                        res_found <= 1'b1; res_expired <= rd_expired;
                        res_slot <= idx;
                        res_val <= rd_val; res_isint <= rd_isint; res_exp <= rd_exp;
                        res_kptr <= rd_kptr; res_klen <= rd_klen;
                        if (rd_expired) begin live <= live - 1'b1; tombs <= tombs + 1'b1; end
                        state <= S_SEMIT;
                    end else if (idx == {SLOT_AW{1'b1}} || nscan + 1'b1 >= c_count) begin
                        res_status <= R_END; res_last <= 1'b1; res_found <= 1'b0; res_expired <= 1'b0;
                        res_val <= '0; res_isint <= 1'b0; res_exp <= '0; res_kptr <= '0; res_klen <= '0;
                        res_slot <= idx + 1'b1;                  // wraps to 0 at the end
                        state <= S_RES;
                    end else begin
                        idx <= idx + 1'b1;
                        nscan <= nscan + 1'b1;
                    end
                end
                S_SEMIT: if (res_ready) begin
                    if (idx == {SLOT_AW{1'b1}} || nscan + 1'b1 >= c_count) begin
                        res_status <= R_END; res_last <= 1'b1; res_found <= 1'b0; res_expired <= 1'b0;
                        res_val <= '0; res_isint <= 1'b0; res_exp <= '0; res_kptr <= '0; res_klen <= '0;
                        res_slot <= idx + 1'b1;
                        state <= S_RES;
                    end else begin
                        idx <= idx + 1'b1;
                        nscan <= nscan + 1'b1;
                        state <= S_SRD;
                    end
                end
                S_FLUSH: begin
                    if (idx == {SLOT_AW{1'b1}}) begin
                        live <= '0; tombs <= '0;
                        res_status <= R_END; res_last <= 1'b1;
                        state <= S_RES;
                    end
                    idx <= idx + 1'b1;
                end
                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
