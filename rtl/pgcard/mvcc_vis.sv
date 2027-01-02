// MVCC visibility fast path of a PostgreSQL heap tuple against a snapshot.
//
// Follows HeapTupleSatisfiesMVCC in src/backend/access/heap/heapam_visibility.c
// at tag REL_19_0 (lines 939-1096) and XidInMVCCSnapshot in
// src/backend/utils/time/snapmgr.c:1904-1961. Every decision that the C code
// takes from the tuple header, the snapshot and the current transaction is taken
// here in one clock. Decisions that need shared state go back to the firmware:
//   RES_CLOG_XMIN / RES_CLOG_XMAX: the C code would call TransactionIdDidCommit
//     (pg_xact lookup, heapam_visibility.c:1007 and :1074). The firmware looks the
//     xid up, sets HEAP_XMIN_COMMITTED/INVALID or HEAP_XMAX_COMMITTED/INVALID in
//     the page (SetHintBitsExt) and submits the tuple again.
//   RES_SLOW: MultiXact xmax (HeapTupleGetUpdateXid, :974 and :1034), combo
//     command ids (HeapTupleHeaderGetCmin/Cmax through the combocid map),
//     HEAP_MOVED tuples (HeapTupleCleanMoved, :961) and snapshots whose xip array
//     does not fit NXIP entries (the firmware then runs the whole check).
// Subtransactions are not modelled: the snapshot carries only top-level xids.
//
// Handshake: one tuple per in_valid/in_ready transfer, result registered on
// out_valid/out_ready one clock later. The snapshot and current-transaction
// inputs must be stable while tuples are in flight. in_tag is passed through.
module mvcc_vis #(
    parameter int NXIP = 8
) (
    input  logic              clk,
    input  logic              rst,
    // snapshot: xmin ("all XID < xmin are visible"), xmax ("all XID >= xmax are
    // invisible"), xip[0..xcnt-1] in progress at snapshot time
    input  logic [31:0]       snap_xmin,
    input  logic [31:0]       snap_xmax,
    input  logic [NXIP*32-1:0] snap_xip,
    input  logic [7:0]        snap_xcnt,
    input  logic              snap_overflow,   // xcnt > NXIP
    input  logic [31:0]       cur_xid,         // 0 if the transaction has no xid
    input  logic [31:0]       cur_cid,         // snapshot->curcid
    // tuple header fields
    input  logic              in_valid,
    output logic              in_ready,
    input  logic [31:0]       in_xmin,
    input  logic [31:0]       in_xmax,
    input  logic [31:0]       in_cid,
    input  logic [15:0]       in_infomask,
    input  logic [15:0]       in_tag,
    // result
    output logic              out_valid,
    input  logic              out_ready,
    output logic [2:0]        out_res,
    output logic [31:0]       out_xid,         // xid for RES_CLOG_*
    output logic [15:0]       out_tag
);
    localparam logic [2:0] RES_INVISIBLE = 3'd0;
    localparam logic [2:0] RES_VISIBLE   = 3'd1;
    localparam logic [2:0] RES_CLOG_XMIN = 3'd2;
    localparam logic [2:0] RES_CLOG_XMAX = 3'd3;
    localparam logic [2:0] RES_SLOW      = 3'd4;

    // XidInMVCCSnapshot answer: no, yes, or unknown (xip overflow)
    localparam logic [1:0] SN_NO = 2'd0, SN_YES = 2'd1, SN_UNK = 2'd2;

    // TransactionIdIsNormal: xid >= FirstNormalTransactionId (3)
    function automatic logic is_normal(input logic [31:0] x);
        is_normal = (x >= 32'd3);
    endfunction

    // TransactionIdPrecedes (src/include/access/transam.h:263): unsigned
    // compare if either id is permanent, modulo-2^32 compare otherwise.
    function automatic logic precedes(input logic [31:0] a, input logic [31:0] b);
        /* verilator lint_off UNUSEDSIGNAL */
        logic [31:0] d;   // only the sign bit is used
        /* verilator lint_on UNUSEDSIGNAL */
        d = a - b;
        if (!is_normal(a) || !is_normal(b)) precedes = (a < b);
        else precedes = d[31];
    endfunction

    function automatic logic [1:0] in_snap(input logic [31:0] x,
                                           input logic [31:0] sxmin,
                                           input logic [31:0] sxmax,
                                           input logic [NXIP*32-1:0] xip,
                                           input logic [7:0] xcnt,
                                           input logic ovf);
        logic hit;
        hit = 1'b0;
        if (precedes(x, sxmin)) in_snap = SN_NO;          // snapmgr.c:1915
        else if (!precedes(x, sxmax)) in_snap = SN_YES;   // snapmgr.c:1918
        else if (ovf) in_snap = SN_UNK;
        else begin
            for (int i = 0; i < NXIP; i++)
                if (8'(i) < xcnt && xip[32 * i +: 32] == x) hit = 1'b1;
            in_snap = hit ? SN_YES : SN_NO;                // snapmgr.c:1959
        end
    endfunction

    logic [1:0] sn_xmin, sn_xmax;
    logic       cur_xmin, cur_xmax;
    logic       xmin_committed, xmin_invalid, xmin_frozen, xmax_invalid, xmax_committed;
    logic       is_multi, locked_only, combocid, moved, cid_ge;
    logic [2:0] res;
    logic [31:0] res_xid;

    assign sn_xmin        = in_snap(in_xmin, snap_xmin, snap_xmax, snap_xip, snap_xcnt, snap_overflow);
    assign sn_xmax        = in_snap(in_xmax, snap_xmin, snap_xmax, snap_xip, snap_xcnt, snap_overflow);
    // TransactionIdIsCurrentTransactionId: false for non-normal xids
    assign cur_xmin       = is_normal(in_xmin) && in_xmin == cur_xid;
    assign cur_xmax       = is_normal(in_xmax) && in_xmax == cur_xid;
    assign xmin_committed = in_infomask[8];                        // HEAP_XMIN_COMMITTED 0x0100
    assign xmin_invalid   = in_infomask[9] && !in_infomask[8];     // HeapTupleHeaderXminInvalid
    assign xmin_frozen    = in_infomask[9] && in_infomask[8];      // HEAP_XMIN_FROZEN
    assign xmax_committed = in_infomask[10];                       // HEAP_XMAX_COMMITTED 0x0400
    assign xmax_invalid   = in_infomask[11];                       // HEAP_XMAX_INVALID 0x0800
    assign is_multi       = in_infomask[12];                       // HEAP_XMAX_IS_MULTI 0x1000
    assign combocid       = in_infomask[5];                        // HEAP_COMBOCID 0x0020
    assign moved          = in_infomask[15] || in_infomask[14];    // HEAP_MOVED
    // HEAP_XMAX_IS_LOCKED_ONLY (htup_details.h:262)
    assign locked_only    = in_infomask[7] || ((in_infomask & 16'h1050) == 16'h0040);
    assign cid_ge         = (in_cid >= cur_cid);                   // cmin/cmax >= curcid

    always_comb begin
        res            = RES_INVISIBLE;
        res_xid        = 32'd0;

        if (!xmin_committed) begin                                 // :956
            if (xmin_invalid) res = RES_INVISIBLE;                 // :958
            else if (moved) res = RES_SLOW;                        // :961
            else if (cur_xmin) begin                               // :963
                if (combocid) res = RES_SLOW;
                else if (cid_ge) res = RES_INVISIBLE;              // :965 inserted after scan started
                else if (xmax_invalid) res = RES_VISIBLE;          // :968
                else if (locked_only) res = RES_VISIBLE;           // :971
                else if (is_multi) res = RES_SLOW;                 // :974
                else if (!cur_xmax) res = RES_VISIBLE;             // :992 deleting subxact aborted
                else if (cid_ge) res = RES_VISIBLE;                // :1000 deleted after scan started
                else res = RES_INVISIBLE;                          // :1003
            end
            else if (sn_xmin == SN_YES) res = RES_INVISIBLE;       // :1005
            else if (sn_xmin == SN_UNK) res = RES_SLOW;
            else begin
                res = RES_CLOG_XMIN;                               // :1007 TransactionIdDidCommit
                res_xid = in_xmin;
            end
        end
        else if (!xmin_frozen && sn_xmin == SN_YES) res = RES_INVISIBLE;   // :1021
        else if (!xmin_frozen && sn_xmin == SN_UNK) res = RES_SLOW;
        else begin
            // by here, the inserting transaction has committed (:1026)
            if (xmax_invalid) res = RES_VISIBLE;                   // :1028
            else if (locked_only) res = RES_VISIBLE;               // :1031
            else if (is_multi) res = RES_SLOW;                     // :1034
            else if (!xmax_committed) begin                        // :1061
                if (cur_xmax) begin                                // :1063
                    if (combocid) res = RES_SLOW;
                    else if (cid_ge) res = RES_VISIBLE;            // :1066
                    else res = RES_INVISIBLE;                      // :1068
                end
                else if (sn_xmax == SN_YES) res = RES_VISIBLE;     // :1072
                else if (sn_xmax == SN_UNK) res = RES_SLOW;
                else begin
                    res = RES_CLOG_XMAX;                           // :1074 TransactionIdDidCommit
                    res_xid = in_xmax;
                end
            end
            else if (sn_xmax == SN_YES) res = RES_VISIBLE;         // :1090 treat as still in progress
            else if (sn_xmax == SN_UNK) res = RES_SLOW;
            else res = RES_INVISIBLE;                              // :1095 xmax transaction committed
        end
    end

    assign in_ready = !out_valid || out_ready;

    always_ff @(posedge clk) begin
        if (rst) begin
            out_valid <= 1'b0;
            out_res   <= 3'd0;
            out_xid   <= 32'd0;
            out_tag   <= 16'd0;
        end else if (in_ready) begin
            out_valid <= in_valid;
            if (in_valid) begin
                out_res <= res;
                out_xid <= res_xid;
                out_tag <= in_tag;
            end
        end
    end
endmodule
