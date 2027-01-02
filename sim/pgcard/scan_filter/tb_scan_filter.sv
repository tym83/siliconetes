// Self-checking testbench for scan_filter (with mvcc_vis inside).
// Models the page buffer SRAM (1024 x 64, one clock read latency), loads pages
// and runs scans from vectors.txt (see gen_vectors.py). The output port is
// stalled on every fifth clock to exercise the handshake.
// trace.out: "<cycle> O <off> <kind> <res> <xid>" per output and
//            "<cycle> D <ntup> <nout> <scan cycles>" per scan.
`timescale 1ns/1ps
module tb_scan_filter;
    localparam NXIP = 8, NTERM = 4;
    reg clk = 1'b0, rst = 1'b1;
    reg [63:0] mem [0:1023];
    reg [63:0] rdata;
    wire mem_re;
    wire [9:0] mem_addr;
    always @(posedge clk) if (mem_re) rdata <= mem[mem_addr];

    reg [31:0] s_xmin, s_xmax, cur_xid, cur_cid;
    reg [NXIP*32-1:0] xip;
    reg [7:0] xcnt;
    reg ovf;
    reg [2:0] nterm;
    reg [NTERM*13-1:0] toff;
    reg [NTERM-1:0] tw8;
    reg [NTERM*3-1:0] top;
    reg [NTERM*64-1:0] tval;
    reg start_valid = 1'b0;
    reg [15:0] first, last;
    wire start_ready, out_valid, done;
    wire [15:0] out_off, done_ntup, done_nout;
    wire [1:0] out_kind;
    wire [2:0] out_res;
    wire [31:0] out_xid;
    reg out_ready;

    scan_filter #(.NXIP(NXIP), .NTERM(NTERM)) dut (
        .clk(clk), .rst(rst), .mem_re(mem_re), .mem_addr(mem_addr), .mem_rdata(rdata),
        .snap_xmin(s_xmin), .snap_xmax(s_xmax), .snap_xip(xip), .snap_xcnt(xcnt), .snap_overflow(ovf),
        .cur_xid(cur_xid), .cur_cid(cur_cid), .nterm(nterm), .term_off(toff), .term_w8(tw8),
        .term_op(top), .term_val(tval), .start_valid(start_valid), .start_ready(start_ready),
        .first_off(first), .last_off(last), .out_valid(out_valid), .out_ready(out_ready),
        .out_off(out_off), .out_kind(out_kind), .out_res(out_res), .out_xid(out_xid),
        .done(done), .done_ntup(done_ntup), .done_nout(done_nout));

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;
    always @(negedge clk) out_ready = (cycle % 5) != 0;

    reg [15:0] e_off [0:1023];
    reg [1:0]  e_kind [0:1023];
    reg [2:0]  e_res [0:1023];
    reg [31:0] e_xid [0:1023];
    integer nexp, ngot, nerr = 0, nscan = 0, scan_done, t0;
    integer ft;

    always @(posedge clk) if (!rst) begin
        if (out_valid && out_ready) begin
            $fdisplay(ft, "%0d O %h %h %h %h", cycle, out_off, out_kind, out_res, out_xid);
            if (ngot >= nexp || out_off !== e_off[ngot] || out_kind !== e_kind[ngot] ||
                out_res !== e_res[ngot] || out_xid !== e_xid[ngot]) begin
                nerr = nerr + 1;
                if (nerr < 10) $display("scan %0d mismatch at output %0d: got off=%0d kind=%0d res=%0d xid=%h",
                                        nscan, ngot, out_off, out_kind, out_res, out_xid);
            end
            ngot = ngot + 1;
        end
        if (done) begin
            scan_done = 1;
            $fdisplay(ft, "%0d D %0d %0d %0d", cycle, done_ntup, done_nout, cycle - t0);
        end
    end

    integer fd, r, ty, i, total_cycles = 0, total_tup = 0;
    reg [31:0] a, b, c, d, e, f, g, h, id;
    reg [NXIP*32-1:0] vx;
    reg [63:0] w;
    reg [NTERM*13-1:0] v_off;
    reg [NTERM*64-1:0] v_val;
    initial begin
        ft = $fopen("trace.out", "w");
        fd = $fopen("vectors.txt", "r");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        repeat (3) @(negedge clk);
        rst = 1'b0;
        r = $fscanf(fd, "%h", ty);
        while (r == 1) begin
            if (ty == 0) begin
                r = $fscanf(fd, "%h %h\n", a, w);
                mem[a[9:0]] = w;
            end else if (ty == 1) begin
                r = $fscanf(fd, "%h %h %h %h %h %h %h %h %h %h %h %h %h %h %h %h\n",
                            a, b, c, d, vx, e, f, g, v_off, h, i, v_val, first, last, nexp, id);
                s_xmin = a; s_xmax = b; xcnt = c[7:0]; ovf = d[0]; xip = vx; cur_xid = e; cur_cid = f;
                nterm = g[2:0]; toff = v_off; tw8 = h[NTERM-1:0]; top = i[NTERM*3-1:0]; tval = v_val;
                for (i = 0; i < nexp; i = i + 1) begin
                    r = $fscanf(fd, "%h %h %h %h %h\n", ty, a, b, c, d);
                    e_off[i] = a[15:0]; e_kind[i] = b[1:0]; e_res[i] = c[2:0]; e_xid[i] = d;
                end
                ngot = 0; scan_done = 0;
                @(negedge clk);
                start_valid = 1'b1;
                t0 = cycle;
                @(posedge clk);
                while (!start_ready) @(posedge clk);
                @(negedge clk);
                start_valid = 1'b0;
                while (!scan_done) @(negedge clk);
                if (ngot != nexp) begin
                    nerr = nerr + 1;
                    $display("scan %0d: %0d outputs, expected %0d", nscan, ngot, nexp);
                end
                $display("scan %0d: tuples=%0d outputs=%0d cycles=%0d", id, dut.done_ntup, ngot, cycle - t0);
                total_cycles = total_cycles + (cycle - t0);
                total_tup = total_tup + dut.done_ntup;
                nscan = nscan + 1;
            end
            r = $fscanf(fd, "%h", ty);
        end
        $fclose(fd); $fclose(ft);
        $display("scans=%0d tuples=%0d cycles=%0d errors=%0d", nscan, total_tup, total_cycles, nerr);
        if (nerr == 0 && nscan > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
