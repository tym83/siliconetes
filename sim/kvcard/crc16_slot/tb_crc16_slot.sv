// Self-checking testbench for crc16_slot. One beat per clock, back to back.
// trace.out: "<cycle> <slot> <crc> <tag>" per finished key.
`timescale 1ns/1ps
module tb_crc16_slot;
    reg clk = 1'b0, rst = 1'b1;
    reg in_valid = 1'b0, in_first = 1'b0, in_last = 1'b0;
    reg [63:0] in_data = 64'd0;
    reg [3:0] in_nbytes = 4'd0;
    wire in_ready, out_valid, out_tag;
    wire [13:0] out_slot;
    wire [15:0] out_crc;

    crc16_slot dut (.clk(clk), .rst(rst), .in_valid(in_valid), .in_ready(in_ready), .in_first(in_first),
                    .in_last(in_last), .in_data(in_data), .in_nbytes(in_nbytes), .out_valid(out_valid),
                    .out_slot(out_slot), .out_crc(out_crc), .out_tag(out_tag));

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;

    reg [15:0] exp_slot [0:4095];
    reg [15:0] exp_crc [0:4095];
    reg        exp_tag [0:4095];
    integer nexp = 0, ngot = 0, nerr = 0, nbeat = 0, nbytes = 0, ntag = 0;
    always @(posedge clk) if (!rst && out_valid) begin
        $fdisplay(ft, "%0d %04h %04h %0d", cycle, out_slot, out_crc, out_tag);
        if ({2'b00, out_slot} !== exp_slot[ngot] || out_crc !== exp_crc[ngot] || out_tag !== exp_tag[ngot]) begin
            nerr = nerr + 1;
            $display("mismatch key %0d: got slot %0d crc %h tag %0d expected slot %0d crc %h tag %0d",
                     ngot, out_slot, out_crc, out_tag, exp_slot[ngot], exp_crc[ngot], exp_tag[ngot]);
        end
        if (ngot == 0) $display("key 0 \"123456789\": crc16=%h slot=%0d", out_crc, out_slot);
        if (ngot == 1) $display("key 1 \"somekey\": slot=%0d", out_slot);
        if (ngot == 2) $display("key 2 \"foo{hash_tag}\": slot=%0d tag=%0d", out_slot, out_tag);
        if (out_tag) ntag = ntag + 1;
        ngot = ngot + 1;
    end

    integer fd, ft, r, t0, t1;
    reg f, l, tg;
    reg [3:0] n;
    reg [63:0] d;
    reg [15:0] s, c;
    initial begin
        fd = $fopen("vectors.txt", "r");
        ft = $fopen("trace.out", "w");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        repeat (3) @(negedge clk);
        rst = 1'b0;
        t0 = cycle;
        r = $fscanf(fd, "%h %h %h %h %h %h %h\n", f, l, n, d, s, c, tg);
        while (r == 7) begin
            in_valid = 1'b1; in_first = f; in_last = l; in_nbytes = n; in_data = d;
            if (l) begin exp_slot[nexp] = s; exp_crc[nexp] = c; exp_tag[nexp] = tg; nexp = nexp + 1; end
            nbeat = nbeat + 1; nbytes = nbytes + n;
            @(negedge clk);
            r = $fscanf(fd, "%h %h %h %h %h %h %h\n", f, l, n, d, s, c, tg);
        end
        in_valid = 1'b0;
        t1 = cycle;
        repeat (3) @(negedge clk);
        $fclose(fd); $fclose(ft);
        $display("keys=%0d hashtag_keys=%0d beats=%0d bytes=%0d cycles=%0d errors=%0d (8 bytes/clock, slot valid 1 clock after the last beat)",
                 ngot, ntag, nbeat, nbytes, t1 - t0, nerr);
        if (nerr == 0 && ngot == nexp && nexp > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
