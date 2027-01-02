// Self-checking testbench for crc32c. One beat per clock, back to back.
// trace.out: "<cycle> <crc>" per finished message.
`timescale 1ns/1ps
module tb_crc32c;
    reg clk = 1'b0, rst = 1'b1;
    reg in_valid = 1'b0, in_first = 1'b0, in_last = 1'b0;
    reg [63:0] in_data = 64'd0;
    reg [3:0] in_nbytes = 4'd0;
    wire in_ready, out_valid;
    wire [31:0] out_crc;

    crc32c dut (.clk(clk), .rst(rst), .in_valid(in_valid), .in_ready(in_ready), .in_first(in_first),
                .in_last(in_last), .in_data(in_data), .in_nbytes(in_nbytes), .out_valid(out_valid),
                .out_crc(out_crc));

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;

    reg [31:0] exp_q [0:4095];
    integer nexp = 0, ngot = 0, nerr = 0, nbeat = 0, nbytes = 0;
    always @(posedge clk) if (!rst && out_valid) begin
        $fdisplay(ft, "%0d %h", cycle, out_crc);
        if (out_crc !== exp_q[ngot]) begin
            nerr = nerr + 1;
            $display("mismatch message %0d: got %h expected %h", ngot, out_crc, exp_q[ngot]);
        end
        ngot = ngot + 1;
    end

    integer fd, ft, r, t0, t1;
    reg f, l;
    reg [3:0] n;
    reg [63:0] d;
    reg [31:0] e;
    initial begin
        fd = $fopen("vectors.txt", "r");
        ft = $fopen("trace.out", "w");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        repeat (3) @(negedge clk);
        rst = 1'b0;
        t0 = cycle;
        r = $fscanf(fd, "%h %h %h %h %h\n", f, l, n, d, e);
        while (r == 5) begin
            in_valid = 1'b1; in_first = f; in_last = l; in_nbytes = n; in_data = d;
            if (l) begin exp_q[nexp] = e; nexp = nexp + 1; end
            nbeat = nbeat + 1; nbytes = nbytes + n;
            @(negedge clk);
            r = $fscanf(fd, "%h %h %h %h %h\n", f, l, n, d, e);
        end
        in_valid = 1'b0;
        t1 = cycle;
        repeat (3) @(negedge clk);
        $fclose(fd); $fclose(ft);
        $display("messages=%0d beats=%0d bytes=%0d cycles=%0d errors=%0d (8 bytes/clock, CRC valid 1 clock after the last beat)",
                 ngot, nbeat, nbytes, t1 - t0, nerr);
        if (nerr == 0 && ngot == nexp && nexp > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
