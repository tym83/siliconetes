// Self-checking testbench for netpol_card.
// Reads vectors.txt (8 hex fields per line, see gen_vectors.py), programs
// rules, sends packet bursts back to back (one header per clock), checks every
// verdict and the counters. Writes trace.out (<cycle> <allow> <selected> <hit>
// <rule> for verdicts, <cycle> c <idx> <value> for counter reads) and prints
// PASS or FAIL. Plain Verilog-2005 style so that it also runs on a gate-level netlist.
`timescale 1ns/1ps
module tb_netpol_card;
    localparam MAXL = 4096;

    reg         clk = 1'b0;
    reg         rst = 1'b1;
    reg         pkt_valid = 1'b0;
    reg  [15:0] pkt_src = 0, pkt_dst = 0, pkt_dport = 0;
    reg  [7:0]  pkt_proto = 0;
    reg         prog_valid = 1'b0, prog_en = 1'b0, prog_src_any = 1'b0;
    reg  [3:0]  prog_idx = 0;
    reg  [15:0] prog_dst = 0, prog_src = 0, prog_dport = 0;
    reg  [7:0]  prog_proto = 0;
    reg         cnt_clear = 1'b0;
    reg  [4:0]  cnt_idx = 0;
    wire        v_valid, v_allow, v_selected, v_hit;
    wire [3:0]  v_rule;
    wire [31:0] cnt_data;

    netpol_card dut (
        .clk(clk), .rst(rst), .pkt_valid(pkt_valid), .pkt_src(pkt_src), .pkt_dst(pkt_dst),
        .pkt_dport(pkt_dport), .pkt_proto(pkt_proto), .v_valid(v_valid), .v_allow(v_allow),
        .v_selected(v_selected), .v_hit(v_hit), .v_rule(v_rule), .prog_valid(prog_valid),
        .prog_idx(prog_idx), .prog_en(prog_en), .prog_dst(prog_dst), .prog_src(prog_src),
        .prog_src_any(prog_src_any), .prog_dport(prog_dport), .prog_proto(prog_proto),
        .cnt_clear(cnt_clear), .cnt_idx(cnt_idx), .cnt_data(cnt_data)
    );

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;

    reg [31:0] op [0:MAXL-1];
    reg [31:0] fa [0:MAXL-1], fb [0:MAXL-1], fc [0:MAXL-1], fd_ [0:MAXL-1];
    reg [31:0] fe [0:MAXL-1], ff [0:MAXL-1], fg [0:MAXL-1];
    reg [5:0]  exp_v [0:MAXL-1];     // {allow, hit, rule}
    integer    t_in  [0:MAXL-1];
    integer    t_out [0:MAXL-1];
    integer nl, fd, ft, r, i, nin, nout, nerr, lat, burst, bstart;
    reg [31:0] v0, v1, v2, v3, v4, v5, v6, v7;

    // verdict monitor
    always @(posedge clk) begin
        if (!rst && v_valid) begin
            $fdisplay(ft, "%0d %h %h %h %h", cycle, v_allow, v_selected, v_hit, v_rule);
            if ({v_allow, v_hit, v_rule} !== exp_v[nout]) begin
                nerr = nerr + 1;
                if (nerr < 10) $display("packet %0d: got allow=%b hit=%b rule=%0d expected %b",
                                        nout, v_allow, v_hit, v_rule, exp_v[nout]);
            end
            t_out[nout] = cycle;
            nout = nout + 1;
        end
    end

    task drain;
        begin
            while (nout < nin) @(negedge clk);
            @(negedge clk);
        end
    endtask

    initial begin
        nl = 0; nin = 0; nout = 0; nerr = 0; lat = 0;
        fd = $fopen("vectors.txt", "r");
        ft = $fopen("trace.out", "w");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        r = $fscanf(fd, "%h %h %h %h %h %h %h %h\n", v0, v1, v2, v3, v4, v5, v6, v7);
        while (r == 8) begin
            op[nl] = v0; fa[nl] = v1; fb[nl] = v2; fc[nl] = v3; fd_[nl] = v4;
            fe[nl] = v5; ff[nl] = v6; fg[nl] = v7;
            nl = nl + 1;
            r = $fscanf(fd, "%h %h %h %h %h %h %h %h\n", v0, v1, v2, v3, v4, v5, v6, v7);
        end
        $fclose(fd);
        repeat (3) @(negedge clk);
        rst = 1'b0;
        @(negedge clk);
        i = 0;
        while (i < nl) begin
            if (op[i] == 1) begin
                // one burst of consecutive packet lines, one header per clock
                burst = 0; bstart = nin;
                while (i < nl && op[i] == 1) begin
                    pkt_valid = 1'b1;
                    pkt_src = fa[i][15:0]; pkt_dst = fb[i][15:0];
                    pkt_dport = fc[i][15:0]; pkt_proto = fd_[i][7:0];
                    exp_v[nin] = {fe[i][0], ff[i][0], fg[i][3:0]};
                    t_in[nin] = cycle;
                    nin = nin + 1; burst = burst + 1; i = i + 1;
                    @(negedge clk);
                end
                pkt_valid = 1'b0;
                drain;
                lat = t_out[nin - 1] - t_in[nin - 1];
                $display("burst of %0d packets: sent in %0d cycles, verdict latency %0d cycles",
                         burst, t_in[nin - 1] - t_in[bstart] + 1, lat);
            end else begin
                drain;
                if (op[i] == 0) begin
                    prog_valid = 1'b1; prog_idx = fa[i][3:0]; prog_en = fb[i][0];
                    prog_dst = fc[i][15:0]; prog_src = fd_[i][15:0]; prog_src_any = fe[i][0];
                    prog_dport = ff[i][15:0]; prog_proto = fg[i][7:0];
                    @(negedge clk);
                    prog_valid = 1'b0;
                end else if (op[i] == 2) begin
                    cnt_idx = fa[i][4:0];
                    @(negedge clk);
                    $fdisplay(ft, "%0d c %h %h", cycle, cnt_idx, cnt_data);
                    if (cnt_data !== fb[i]) begin
                        nerr = nerr + 1;
                        $display("counter %0d: got %0d expected %0d", cnt_idx, cnt_data, fb[i]);
                    end
                end else if (op[i] == 3) begin
                    cnt_clear = 1'b1;
                    @(negedge clk);
                    cnt_clear = 1'b0;
                end
                i = i + 1;
            end
        end
        drain;
        $fclose(ft);
        $display("packets=%0d verdicts=%0d errors=%0d", nin, nout, nerr);
        if (nerr == 0 && nout == nin && nin > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
