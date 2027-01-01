// Self-checking testbench for yaml_lexer.
// Reads vectors.txt ("0 <last> <byte>" input bytes, "1 <type> <style> <off> <len>"
// expected tokens), streams every manifest twice: pass 0 with the sink always
// ready (cycle measurement), pass 1 with pseudo-random gaps on both sides.
// Writes trace.out (<cycle> <type> <style> <off> <len>) and prints PASS or FAIL.
// Plain Verilog-2005 style so that it also runs on a gate-level netlist.
`timescale 1ns/1ps
module tb_yaml_lexer;
    localparam MAXB = 32768;
    localparam MAXT = 16384;

    reg         clk = 1'b0;
    reg         rst = 1'b1;
    reg         in_valid = 1'b0;
    reg  [7:0]  in_data = 8'd0;
    reg         in_last = 1'b0;
    reg         out_ready = 1'b0;
    wire        in_ready;
    wire        out_valid;
    wire [3:0]  out_type;
    wire [1:0]  out_style;
    wire [23:0] out_off;
    wire [15:0] out_len;

    yaml_lexer dut (
        .clk(clk), .rst(rst), .in_valid(in_valid), .in_ready(in_ready), .in_data(in_data),
        .in_last(in_last), .out_valid(out_valid), .out_ready(out_ready), .out_type(out_type),
        .out_style(out_style), .out_off(out_off), .out_len(out_len)
    );

    always #5 clk = ~clk;
    integer cycle = 0;
    always @(posedge clk) cycle <= cycle + 1;

    reg  [8:0]  bmem [0:MAXB-1];     // {last, byte}
    reg  [45:0] tmem [0:MAXT-1];     // {type, style, off, len}
    integer nbytes, ntok;

    integer fd, ft, r, kind, a1, a2, a3, a4;
    integer pass, bi, ti, nerr, running;
    integer s_bytes, s_tok, s_start, s_idx;
    reg [15:0] lfsr;
    reg [45:0] got;

    // Input driver: holds in_valid until accepted.
    always @(posedge clk) begin
        if (rst || !running) begin
            in_valid <= 1'b0;
        end else if (!in_valid || in_ready) begin
            if (in_valid) bi = bi + 1;
            if (bi < nbytes && (pass == 0 || lfsr[1:0] != 2'b00)) begin
                in_valid <= 1'b1;
                in_data  <= bmem[bi][7:0];
                in_last  <= bmem[bi][8];
            end else begin
                in_valid <= 1'b0;
            end
        end
    end

    // Output monitor.
    always @(posedge clk) begin
        lfsr <= rst ? 16'hACE1 : {lfsr[14:0], lfsr[15] ^ lfsr[13] ^ lfsr[12] ^ lfsr[10]};
        if (!rst && running) begin
            if (in_valid && in_ready) s_bytes = s_bytes + 1;
            if (out_valid && out_ready) begin
                got = {out_type, out_style, out_off, out_len};
                $fdisplay(ft, "%0d %h %h %h %h", cycle, out_type, out_style, out_off, out_len);
                if (ti >= ntok || got !== tmem[ti]) begin
                    nerr = nerr + 1;
                    if (nerr < 10)
                        $display("pass %0d token %0d: got %h %h %h %h expected %h", pass, ti,
                                 out_type, out_style, out_off, out_len, tmem[ti]);
                end
                ti = ti + 1;
                s_tok = s_tok + 1;
                if (out_type == 4'hF) begin
                    if (pass == 0 && s_idx < 4)
                        $display("stream %0d: bytes=%0d tokens=%0d cycles=%0d cycles_per_byte_x1000=%0d",
                                 s_idx, s_bytes, s_tok, cycle + 1 - s_start,
                                 ((cycle + 1 - s_start) * 1000) / s_bytes);
                    s_idx = s_idx + 1; s_bytes = 0; s_tok = 0; s_start = cycle + 1;
                end
            end
            out_ready <= (pass == 0) ? 1'b1 : (lfsr[3:2] != 2'b00);
        end
    end

    initial begin
        nbytes = 0; ntok = 0; nerr = 0; running = 0; pass = 0; bi = 0; ti = 0;
        s_bytes = 0; s_tok = 0; s_idx = 0; s_start = 0;
        fd = $fopen("vectors.txt", "r");
        ft = $fopen("trace.out", "w");
        if (fd == 0) begin $display("FAIL: cannot open vectors.txt"); $finish; end
        r = $fscanf(fd, "%h", kind);
        while (r == 1) begin
            if (kind == 0) begin
                r = $fscanf(fd, "%h %h\n", a1, a2);
                bmem[nbytes] = {a1[0], a2[7:0]};
                nbytes = nbytes + 1;
            end else begin
                r = $fscanf(fd, "%h %h %h %h\n", a1, a2, a3, a4);
                tmem[ntok] = {a1[3:0], a2[1:0], a3[23:0], a4[15:0]};
                ntok = ntok + 1;
            end
            r = $fscanf(fd, "%h", kind);
        end
        $fclose(fd);
        $display("loaded bytes=%0d tokens=%0d", nbytes, ntok);

        for (pass = 0; pass < 2; pass = pass + 1) begin
            rst = 1'b1;
            repeat (3) @(negedge clk);
            rst = 1'b0;
            bi = 0; ti = 0; s_bytes = 0; s_tok = 0; s_idx = 0; s_start = cycle + 1;
            running = 1;
            while (ti < ntok && cycle < 2000000) @(negedge clk);
            running = 0;
            @(negedge clk);
            $display("pass %0d done at cycle %0d, tokens checked=%0d", pass, cycle, ti);
        end
        $fclose(ft);
        $display("errors=%0d", nerr);
        if (nerr == 0 && ntok > 0) $display("PASS"); else $display("FAIL");
        $finish;
    end
endmodule
