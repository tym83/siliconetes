// Self-checking testbench for sha256_core.
// Reads vectors.txt (<first> <block> <expected digest>), one block per line,
// writes trace.out (<cycle> <digest>) and prints PASS or FAIL.
// Plain Verilog-2005 style so that it also runs on a gate-level netlist.
`timescale 1ns/1ps
module tb_sha256_core;
    localparam DW = 256;
    reg          clk = 1'b0;
    reg          rst = 1'b1;
    reg          in_valid = 1'b0;
    reg          in_first = 1'b0;
    reg  [511:0] in_block = 512'd0;
    wire         in_ready;
    wire [DW-1:0] digest;
    wire         digest_valid;

    sha256_core dut (
        .clk(clk), .rst(rst), .in_valid(in_valid), .in_ready(in_ready),
        .in_first(in_first), .in_block(in_block), .digest(digest), .digest_valid(digest_valid)
    );

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;

    integer fd, ft, r, nblk, nerr, t0, lat;
    reg          f;
    reg  [511:0] blk;
    reg  [DW-1:0] exp_d;

    initial begin
        nblk = 0; nerr = 0; lat = 0;
        fd = $fopen("vectors.txt", "r");
        ft = $fopen("trace.out", "w");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        repeat (3) @(negedge clk);
        rst = 1'b0;
        r = $fscanf(fd, "%h %h %h\n", f, blk, exp_d);
        while (r == 3) begin
            @(negedge clk);
            in_valid = 1'b1; in_first = f; in_block = blk;
            @(posedge clk);
            while (!in_ready) @(posedge clk);
            t0 = cycle;
            @(negedge clk);
            in_valid = 1'b0;
            while (!digest_valid) @(negedge clk);
            lat = cycle - t0;
            $fdisplay(ft, "%0d %h", cycle, digest);
            if (digest !== exp_d) begin
                nerr = nerr + 1;
                $display("mismatch block %0d: got %h expected %h", nblk, digest, exp_d);
            end
            nblk = nblk + 1;
            r = $fscanf(fd, "%h %h %h\n", f, blk, exp_d);
        end
        $fclose(fd); $fclose(ft);
        $display("blocks=%0d errors=%0d latency_per_block=%0d cycles", nblk, nerr, lat);
        if (nerr == 0 && nblk > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
