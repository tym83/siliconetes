// Sequential-scan filter over one 8 KB PostgreSQL heap page.
//
// The page sits in a page buffer SRAM (1024 x 64 bit, synchronous read, one
// clock latency) that the card's DMA fills. The block reads the page header
// (pd_lower, src/include/storage/bufpage.h:184-197), walks the line pointer
// array ItemIdData {lp_off:15, lp_flags:2, lp_len:15} (itemid.h:25-30), reads
// the first 24 bytes of each LP_NORMAL tuple (HeapTupleHeaderData: t_xmin @0,
// t_xmax @4, t_cid @8, t_ctid @12, t_infomask2 @18, t_infomask @20, t_hoff @22;
// htup_details.h), checks visibility with mvcc_vis and evaluates an AND of up to
// NTERM comparisons of fixed-width int4/int8 attributes with a constant.
//
// Attribute addressing follows attcacheoff: the firmware passes the byte offset
// of the attribute from the start of the tuple data (t_hoff), which is fixed for
// every attribute that precedes the first variable-width column when the tuple
// has no NULLs. Tuples with HEAP_HASNULL, or shorter than the attribute, come
// back as K_PRED for the firmware to evaluate the predicate.
//
// Output, one transfer per tuple that the firmware must see (line pointer
// offset number in out_off):
//   K_MATCH  visible and the predicate holds
//   K_CLOG   visibility needs pg_xact for out_xid (mvcc result in out_res)
//   K_SLOW   visibility needs the firmware (multixact, combo cid, xip overflow)
//   K_PRED   visible, predicate left to the firmware
// Invisible tuples and visible tuples that fail the predicate are dropped.
// A start command scans line pointers first_off..last_off (clipped to the page),
// so the firmware can resubmit a single tuple after setting hint bits.
module scan_filter #(
    parameter int NXIP  = 8,
    parameter int NTERM = 4
) (
    input  logic                 clk,
    input  logic                 rst,
    // page buffer read port
    output logic                 mem_re,
    output logic [9:0]           mem_addr,
    input  logic [63:0]          mem_rdata,
    // snapshot and transaction (stable during a scan)
    input  logic [31:0]          snap_xmin,
    input  logic [31:0]          snap_xmax,
    input  logic [NXIP*32-1:0]   snap_xip,
    input  logic [7:0]           snap_xcnt,
    input  logic                 snap_overflow,
    input  logic [31:0]          cur_xid,
    input  logic [31:0]          cur_cid,
    // predicate: nterm terms, each attribute offset, width, operator, constant
    input  logic [2:0]           nterm,
    input  logic [NTERM*13-1:0]  term_off,
    input  logic [NTERM-1:0]     term_w8,     // 1 = int8, 0 = int4
    input  logic [NTERM*3-1:0]   term_op,     // 0 =, 1 <>, 2 <, 3 <=, 4 >, 5 >=
    input  logic [NTERM*64-1:0]  term_val,
    // command
    input  logic                 start_valid,
    output logic                 start_ready,
    input  logic [15:0]          first_off,
    input  logic [15:0]          last_off,
    // results
    output logic                 out_valid,
    input  logic                 out_ready,
    output logic [15:0]          out_off,
    output logic [1:0]           out_kind,
    output logic [2:0]           out_res,
    output logic [31:0]          out_xid,
    // end of scan: one-clock pulse with counters
    output logic                 done,
    output logic [15:0]          done_ntup,   // LP_NORMAL tuples examined
    output logic [15:0]          done_nout    // tuples emitted
);
    localparam logic [1:0] K_MATCH = 2'd0, K_CLOG = 2'd1, K_SLOW = 2'd2, K_PRED = 2'd3;
    localparam logic [2:0] RES_INVISIBLE = 3'd0, RES_VISIBLE = 3'd1, RES_SLOW = 3'd4;

    typedef enum logic [3:0] {
        S_IDLE, S_PGHDR, S_LP, S_T0, S_T1, S_T2, S_ATT, S_VIS, S_WAIT, S_EMIT, S_DONE
    } state_t;
    state_t state;

    logic [15:0] idx, last_eff;
    logic [14:0] lp_off, lp_len;
    logic [31:0] t_xmin, t_xmax, t_cid;
    logic [15:0] t_infomask;
    logic [7:0]  t_hoff;
    logic [2:0]  k;
    logic        pred, shrt;
    logic [15:0] ntup, nout;

    // mvcc_vis
    logic        vis_in_valid, vis_in_ready, vis_out_valid, vis_out_ready;
    logic [2:0]  vis_res;
    logic [31:0] vis_xid;
    logic [15:0] vis_tag;

    mvcc_vis #(.NXIP(NXIP)) u_vis (
        .clk(clk), .rst(rst),
        .snap_xmin(snap_xmin), .snap_xmax(snap_xmax), .snap_xip(snap_xip),
        .snap_xcnt(snap_xcnt), .snap_overflow(snap_overflow),
        .cur_xid(cur_xid), .cur_cid(cur_cid),
        .in_valid(vis_in_valid), .in_ready(vis_in_ready),
        .in_xmin(t_xmin), .in_xmax(t_xmax), .in_cid(t_cid), .in_infomask(t_infomask),
        .in_tag(idx),
        .out_valid(vis_out_valid), .out_ready(vis_out_ready),
        .out_res(vis_res), .out_xid(vis_xid), .out_tag(vis_tag)
    );

    assign vis_in_valid  = (state == S_VIS);
    assign vis_out_ready = (state == S_WAIT);
    assign start_ready   = (state == S_IDLE);

    // word address of line pointer i (1-based): byte 24 + 4*(i-1)
    function automatic logic [9:0] lp_word(input logic [15:0] i);
        /* verilator lint_off UNUSEDSIGNAL */
        logic [15:0] b;   // byte address; the word index is b[12:3]
        /* verilator lint_on UNUSEDSIGNAL */
        b = 16'd24 + ((i - 16'd1) << 2);
        lp_word = b[12:3];
    endfunction

    // term fields padded to 8 entries so that a 3-bit index is always in range
    localparam int NPAD = 8 - NTERM;
    logic [8*13-1:0] off_p;
    logic [7:0]      w8_p;
    logic [8*3-1:0]  op_p;
    logic [8*64-1:0] val_p;
    assign off_p = {{(NPAD*13){1'b0}}, term_off};
    assign w8_p  = {{NPAD{1'b0}}, term_w8};
    assign op_p  = {{(NPAD*3){1'b0}}, term_op};
    assign val_p = {{(NPAD*64){1'b0}}, term_val};

    // current term fields
    logic [12:0] cur_off;
    logic        cur_w8;
    logic [2:0]  cur_op;
    logic [63:0] cur_val;
    logic [2:0]  k_addr;          // term whose word is requested this clock
    logic [7:0]  hoff_now;
    /* verilator lint_off UNUSEDSIGNAL */
    logic [15:0] att_byte;   // byte address of the requested attribute
    /* verilator lint_on UNUSEDSIGNAL */
    logic [12:0] k_off;
    always_comb begin
        cur_off = off_p[13 * k +: 13];
        cur_w8  = w8_p[k];
        cur_op  = op_p[3 * k +: 3];
        cur_val = val_p[64 * k +: 64];
        k_off   = off_p[13 * k_addr +: 13];
        hoff_now = (state == S_T2) ? mem_rdata[55:48] : t_hoff;
        att_byte = {1'b0, lp_off} + {8'd0, hoff_now} + {3'd0, k_off};
    end

    // comparison of the attribute in mem_rdata (term k) with its constant
    /* verilator lint_off UNUSEDSIGNAL */
    logic [15:0] cur_abs;    // byte address of term k; bit 2 selects the int4 half
    /* verilator lint_on UNUSEDSIGNAL */
    logic signed [63:0] av, cv;
    logic        cmp;
    always_comb begin
        cur_abs = {1'b0, lp_off} + {8'd0, t_hoff} + {3'd0, cur_off};
        if (cur_w8) av = mem_rdata;
        else av = cur_abs[2] ? {{32{mem_rdata[63]}}, mem_rdata[63:32]}
                             : {{32{mem_rdata[31]}}, mem_rdata[31:0]};
        cv = cur_val;
        case (cur_op)
            3'd0: cmp = (av == cv);
            3'd1: cmp = (av != cv);
            3'd2: cmp = (av < cv);
            3'd3: cmp = (av <= cv);
            3'd4: cmp = (av > cv);
            3'd5: cmp = (av >= cv);
            default: cmp = 1'b0;
        endcase
    end

    // decision after visibility
    logic        emit;
    logic [1:0]  kind;
    always_comb begin
        emit = 1'b0;
        kind = K_MATCH;
        if (vis_res == RES_VISIBLE) begin
            if ((t_infomask[0] && nterm != 3'd0) || shrt) begin emit = 1'b1; kind = K_PRED; end
            else if (pred) begin emit = 1'b1; kind = K_MATCH; end
        end else if (vis_res == RES_SLOW) begin
            emit = 1'b1; kind = K_SLOW;
        end else if (vis_res != RES_INVISIBLE) begin
            emit = 1'b1; kind = K_CLOG;
        end
    end

    // memory address and read enable
    logic [15:0] pd_lower, nlp, first_eff;
    logic [31:0] lp_raw;
    logic [15:0] need_len;
    always_comb begin
        pd_lower  = mem_rdata[47:32];
        nlp       = (pd_lower > 16'd24) ? ((pd_lower - 16'd24) >> 2) : 16'd0;
        first_eff = (first_off == 16'd0) ? 16'd1 : first_off;
        lp_raw    = (idx[0] == 1'b1) ? mem_rdata[31:0] : mem_rdata[63:32];   // odd i: low half
        need_len  = {8'd0, t_hoff} + {3'd0, cur_off} + (cur_w8 ? 16'd8 : 16'd4);
        k_addr    = (state == S_T2) ? 3'd0 : k + 3'd1;
        mem_re    = 1'b0;
        mem_addr  = 10'd0;
        case (state)
            S_IDLE:  if (start_valid) begin mem_re = 1'b1; mem_addr = 10'd1; end
            S_PGHDR: begin mem_re = 1'b1; mem_addr = lp_word(first_eff); end
            S_LP: begin
                mem_re = 1'b1;
                if (lp_raw[16:15] == 2'd1) mem_addr = lp_raw[12:3];
                else mem_addr = lp_word(idx + 16'd1);
            end
            S_T0: begin mem_re = 1'b1; mem_addr = lp_off[12:3] + 10'd1; end
            S_T1: begin mem_re = 1'b1; mem_addr = lp_off[12:3] + 10'd2; end
            S_T2, S_ATT: begin mem_re = 1'b1; mem_addr = att_byte[12:3]; end
            S_WAIT: if (vis_out_valid && !emit) begin mem_re = 1'b1; mem_addr = lp_word(idx + 16'd1); end
            S_EMIT: if (out_ready) begin mem_re = 1'b1; mem_addr = lp_word(idx + 16'd1); end
            default: ;
        endcase
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            state <= S_IDLE;
            idx <= 16'd0; last_eff <= 16'd0;
            lp_off <= 15'd0; lp_len <= 15'd0;
            t_xmin <= 32'd0; t_xmax <= 32'd0; t_cid <= 32'd0; t_infomask <= 16'd0; t_hoff <= 8'd0;
            k <= 3'd0; pred <= 1'b0; shrt <= 1'b0;
            ntup <= 16'd0; nout <= 16'd0;
            out_valid <= 1'b0; out_off <= 16'd0; out_kind <= 2'd0; out_res <= 3'd0; out_xid <= 32'd0;
            done <= 1'b0; done_ntup <= 16'd0; done_nout <= 16'd0;
        end else begin
            done <= 1'b0;
            case (state)
                S_IDLE: if (start_valid) begin
                    last_eff <= last_off;
                    ntup <= 16'd0; nout <= 16'd0;
                    state <= S_PGHDR;
                end
                S_PGHDR: begin
                    idx <= first_eff;
                    if (nlp < last_eff) last_eff <= nlp;
                    if (first_eff > nlp || first_eff > last_eff) state <= S_DONE;
                    else state <= S_LP;
                end
                S_LP: begin
                    if (lp_raw[16:15] == 2'd1) begin          // LP_NORMAL
                        lp_off <= lp_raw[14:0];
                        lp_len <= lp_raw[31:17];
                        ntup <= ntup + 16'd1;
                        state <= S_T0;
                    end else if (idx >= last_eff) state <= S_DONE;
                    else idx <= idx + 16'd1;
                end
                S_T0: begin t_xmin <= mem_rdata[31:0]; t_xmax <= mem_rdata[63:32]; state <= S_T1; end
                S_T1: begin t_cid <= mem_rdata[31:0]; state <= S_T2; end
                S_T2: begin
                    t_infomask <= mem_rdata[47:32];
                    t_hoff <= mem_rdata[55:48];
                    k <= 3'd0; pred <= 1'b1; shrt <= 1'b0;
                    state <= (nterm == 3'd0) ? S_VIS : S_ATT;
                end
                S_ATT: begin
                    pred <= pred & cmp;
                    if (need_len > {1'b0, lp_len}) shrt <= 1'b1;
                    if (k + 3'd1 >= nterm) state <= S_VIS;
                    k <= k + 3'd1;
                end
                S_VIS: if (vis_in_ready) state <= S_WAIT;
                S_WAIT: if (vis_out_valid) begin
                    if (emit) begin
                        out_valid <= 1'b1;
                        out_off <= vis_tag; out_kind <= kind; out_res <= vis_res; out_xid <= vis_xid;
                        nout <= nout + 16'd1;
                        state <= S_EMIT;
                    end else if (idx >= last_eff) state <= S_DONE;
                    else begin idx <= idx + 16'd1; state <= S_LP; end
                end
                S_EMIT: if (out_ready) begin
                    out_valid <= 1'b0;
                    if (idx >= last_eff) state <= S_DONE;
                    else begin idx <= idx + 16'd1; state <= S_LP; end
                end
                S_DONE: begin
                    done <= 1'b1; done_ntup <= ntup; done_nout <= nout;
                    state <= S_IDLE;
                end
                default: state <= S_IDLE;
            endcase
        end
    end
endmodule
