// Self-checking testbench for kv_probe with behavioral SRAMs (one clock read
// latency) and the parameters of gen_vectors.py. Results are checked field by
// field; res_ready is held low for 0..2 clocks to exercise back-pressure.
// trace.out: "<cycle> <status> <found> <expired> <newkey> <last> <slot> <val> <isint> <exp> <kptr> <klen> <probes>"
// per result. Prints clocks per command (command accepted to last result taken).
`timescale 1ns/1ps
module tb_kv_probe;
    localparam int SLOT_AW = 6, KEY_AW = 10, KBUF_AW = 4, KLEN_W = KBUF_AW + 4;
    localparam int SLOT_W = 10 + KLEN_W + KEY_AW + 1 + 64 + 48;
    reg clk = 1'b0, rst = 1'b1;

    reg cmd_valid = 0; wire cmd_ready;
    reg [2:0] cmd_op = 0, cmd_flags = 0;
    reg [63:0] cmd_val = 0; reg cmd_isint = 0;
    reg [47:0] cmd_exp = 0, cmd_now = 0;
    reg [KEY_AW-1:0] cmd_kptr = 0;
    reg [SLOT_AW-1:0] cmd_cursor = 0;
    reg [SLOT_AW:0] cmd_count = 0;
    reg key_valid = 0; wire key_ready;
    reg [63:0] key_data = 0; reg [3:0] key_nbytes = 0; reg key_last = 0;
    wire res_valid; reg res_ready = 0;
    wire [3:0] res_status; wire res_found, res_expired, res_newkey, res_last, res_isint;
    wire [SLOT_AW-1:0] res_slot; wire [63:0] res_val; wire [47:0] res_exp;
    wire [KEY_AW-1:0] res_kptr; wire [KLEN_W-1:0] res_klen; wire [SLOT_AW:0] res_probes;
    wire [SLOT_AW:0] live, tombs;
    wire st_re, st_we, kh_re, kh_we, kb_we, kb_re;
    wire [SLOT_AW-1:0] st_addr; wire [SLOT_W-1:0] st_wdata; reg [SLOT_W-1:0] st_rdata;
    wire [KEY_AW-1:0] kh_addr; wire [63:0] kh_wdata; reg [63:0] kh_rdata;
    wire [KBUF_AW-1:0] kb_waddr, kb_raddr; wire [63:0] kb_wdata; reg [63:0] kb_rdata;

    kv_probe #(.SLOT_AW(SLOT_AW), .KEY_AW(KEY_AW), .KBUF_AW(KBUF_AW)) dut (
        .clk(clk), .rst(rst), .seed(32'h5EED1234),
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

    reg [SLOT_W-1:0] slots [0:(1<<SLOT_AW)-1];
    reg [63:0] heap [0:(1<<KEY_AW)-1];
    reg [63:0] kbuf [0:(1<<KBUF_AW)-1];
    always @(posedge clk) begin
        if (st_we) slots[st_addr] <= st_wdata;
        if (st_re) st_rdata <= slots[st_addr];
        if (kh_we) heap[kh_addr] <= kh_wdata;
        if (kh_re) kh_rdata <= heap[kh_addr];
        if (kb_we) kbuf[kb_waddr] <= kb_wdata;
        if (kb_re) kb_rdata <= kbuf[kb_raddr];
    end

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;

    integer fd, ft, r, typ, ncmd = 0, nres = 0, nerr = 0, nb, i, t0, dt, stall = 0, nprobe = 0, maxprobe = 0;
    reg [63:0] a1, a2, a3, a4, a5, a6, a7, a8, a9, a10, a11, a12;
    integer cyc_sum [0:6]; integer cyc_n [0:6]; integer cyc_min [0:6]; integer cyc_max [0:6];
    reg [2:0] curop;
    reg done_cmd;

    task automatic read_line;
        r = $fscanf(fd, "%h", typ);
    endtask

    initial begin
        for (i = 0; i < (1 << SLOT_AW); i++) slots[i] = '0;
        for (i = 0; i < 7; i++) begin cyc_sum[i] = 0; cyc_n[i] = 0; cyc_min[i] = 1 << 30; cyc_max[i] = 0; end
        fd = $fopen("vectors.txt", "r");
        ft = $fopen("trace.out", "w");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        repeat (3) @(negedge clk);
        rst = 1'b0;
        @(negedge clk);
        read_line;
        while (r == 1) begin
            if (typ != 0) begin $display("FAIL: expected a command line"); $finish; end
            r = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h\n", a1, a2, a3, a4, a5, a6, a7, a8, a9, a10);
            curop = a1[2:0];
            cmd_op = a1[2:0]; cmd_flags = a2[2:0]; cmd_val = a3; cmd_isint = a4[0]; cmd_exp = a5[47:0];
            cmd_now = a6[47:0]; cmd_kptr = a7[KEY_AW-1:0]; cmd_cursor = a8[SLOT_AW-1:0]; cmd_count = a9[SLOT_AW:0];
            nb = a10;
            cmd_valid = 1;
            while (!cmd_ready) @(negedge clk);
            t0 = cycle;
            @(negedge clk);
            cmd_valid = 0;
            for (i = 0; i < nb; i++) begin
                r = $fscanf(fd, "%h %h %h %h\n", typ, a1, a2, a3);
                key_valid = 1; key_nbytes = a1[3:0]; key_data = a2; key_last = a3[0];
                while (!key_ready) @(negedge clk);
                @(negedge clk);
            end
            key_valid = 0; key_last = 0;
            done_cmd = 0;
            while (!done_cmd) begin
                r = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h %h %h\n", typ, a1, a2, a3, a4, a5, a6, a7, a8, a9, a10, a11, a12);
                if (typ != 2) begin $display("FAIL: expected a result line"); $finish; end
                while (!res_valid) @(negedge clk);
                repeat (stall) @(negedge clk);
                stall = (stall + 1) % 3;
                $fdisplay(ft, "%0d %0d %0d %0d %0d %0d %0d %h %0d %h %0d %0d %0d", cycle, res_status, res_found,
                          res_expired, res_newkey, res_last, res_slot, res_val, res_isint, res_exp, res_kptr,
                          res_klen, res_probes);
                if (res_status !== a1[3:0] || res_found !== a2[0] || res_expired !== a3[0] || res_newkey !== a4[0] ||
                    res_last !== a5[0] || res_slot !== a6[SLOT_AW-1:0] || res_val !== a7 || res_isint !== a8[0] ||
                    res_exp !== a9[47:0] || res_kptr !== a10[KEY_AW-1:0] || res_klen !== a11[KLEN_W-1:0] ||
                    res_probes !== a12[SLOT_AW:0]) begin
                    nerr = nerr + 1;
                    if (nerr < 10)
                        $display("mismatch cmd %0d op %0d: got st=%0d f=%0d e=%0d n=%0d l=%0d slot=%0d val=%h i=%0d exp=%h kptr=%0d klen=%0d pr=%0d; expected st=%0d f=%0d e=%0d n=%0d l=%0d slot=%0d val=%h i=%0d exp=%h kptr=%0d klen=%0d pr=%0d",
                                 ncmd, curop, res_status, res_found, res_expired, res_newkey, res_last, res_slot, res_val,
                                 res_isint, res_exp, res_kptr, res_klen, res_probes,
                                 a1, a2, a3, a4, a5, a6, a7, a8, a9, a10, a11, a12);
                end
                if (curop <= 3'd4) begin
                    nprobe = nprobe + res_probes;
                    if (res_probes > maxprobe) maxprobe = res_probes;
                end
                res_ready = 1;
                @(negedge clk);
                res_ready = 0;
                nres = nres + 1;
                if (curop <= 3'd4 || a5[0]) done_cmd = 1;
            end
            dt = cycle - t0;
            cyc_sum[curop] = cyc_sum[curop] + dt; cyc_n[curop] = cyc_n[curop] + 1;
            if (dt < cyc_min[curop]) cyc_min[curop] = dt;
            if (dt > cyc_max[curop]) cyc_max[curop] = dt;
            ncmd = ncmd + 1;
            read_line;
        end
        $fclose(fd); $fclose(ft);
        $display("commands=%0d results=%0d errors=%0d probes(key commands) total=%0d max=%0d", ncmd, nres, nerr, nprobe, maxprobe);
        $display("clocks per command, command accepted to last result taken (includes key beats and testbench back-pressure of 0..2 clocks per result):");
        $display("  GET    n=%0d min=%0d avg=%0d max=%0d", cyc_n[0], cyc_min[0], cyc_sum[0] / (cyc_n[0] > 0 ? cyc_n[0] : 1), cyc_max[0]);
        $display("  SET    n=%0d min=%0d avg=%0d max=%0d", cyc_n[1], cyc_min[1], cyc_sum[1] / (cyc_n[1] > 0 ? cyc_n[1] : 1), cyc_max[1]);
        $display("  DEL    n=%0d min=%0d avg=%0d max=%0d", cyc_n[2], cyc_min[2], cyc_sum[2] / (cyc_n[2] > 0 ? cyc_n[2] : 1), cyc_max[2]);
        $display("  INCR   n=%0d min=%0d avg=%0d max=%0d", cyc_n[3], cyc_min[3], cyc_sum[3] / (cyc_n[3] > 0 ? cyc_n[3] : 1), cyc_max[3]);
        $display("  EXPIRE n=%0d min=%0d avg=%0d max=%0d", cyc_n[4], cyc_min[4], cyc_sum[4] / (cyc_n[4] > 0 ? cyc_n[4] : 1), cyc_max[4]);
        $display("  SCAN   n=%0d min=%0d avg=%0d max=%0d", cyc_n[5], cyc_min[5], cyc_sum[5] / (cyc_n[5] > 0 ? cyc_n[5] : 1), cyc_max[5]);
        $display("  FLUSH  n=%0d min=%0d avg=%0d max=%0d (64 slots)", cyc_n[6], cyc_min[6], cyc_sum[6] / (cyc_n[6] > 0 ? cyc_n[6] : 1), cyc_max[6]);
        if (nerr == 0 && ncmd > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
