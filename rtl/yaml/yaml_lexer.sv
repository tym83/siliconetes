// Streaming lexer for the Kubernetes-manifest subset of YAML (JSON included).
//
// Bytes in (valid/ready, in_last marks the final byte of a stream), tokens out
// (valid/ready). Each token carries a type, a quoting style, a byte offset
// into the stream and a length. Block structure is turned into INDENT/DEDENT
// tokens the way Python does it; a "- " sequence item opens an indentation
// level at the column of its content. Anything outside the subset (anchors,
// aliases, tags, block scalars, directives, tabs in indentation, unterminated
// quotes, indentation that matches no open level) yields an UNSUPPORTED token
// so firmware can fall back to its software parser.
//
// The lexer advances one state step per clock. A byte is consumed in the step
// that finishes with it; when one byte both closes a token and starts another
// (for example "\n" after a plain scalar), the byte is held for one more step.
// in_ready is therefore a combinational function of the state and in_data.
// After in_last the lexer processes one virtual newline, closes all open
// indentation levels, emits EOF and is ready for the next stream.
module yaml_lexer #(
    parameter int OFFW  = 24,   // byte offset width (streams up to 16 MiB)
    parameter int LENW  = 16,   // token length width
    parameter int DEPTH = 16    // indentation stack depth
) (
    input  logic            clk,
    input  logic            rst,
    input  logic            in_valid,
    output logic            in_ready,
    input  logic [7:0]      in_data,
    input  logic            in_last,
    output logic            out_valid,
    input  logic            out_ready,
    output logic [3:0]      out_type,
    output logic [1:0]      out_style,
    output logic [OFFW-1:0] out_off,
    output logic [LENW-1:0] out_len
);
    // Token types
    localparam logic [3:0] T_INDENT = 4'h1, T_DEDENT = 4'h2, T_NEWLINE = 4'h3, T_DOC_START = 4'h4,
                           T_SEQ_ITEM = 4'h5, T_SCALAR = 4'h6, T_KEY = 4'h7, T_LBRACE = 4'h8,
                           T_RBRACE = 4'h9, T_LBRACK = 4'hA, T_RBRACK = 4'hB, T_COMMA = 4'hC,
                           T_COMMENT = 4'hD, T_UNSUPPORTED = 4'hE, T_EOF = 4'hF;
    // Scalar styles
    localparam logic [1:0] ST_PLAIN = 2'd0, ST_SINGLE = 2'd1, ST_DOUBLE = 2'd2;
    localparam int SPW  = $clog2(DEPTH + 1);
    localparam int IDXW = $clog2(DEPTH);

    typedef enum logic [3:0] {
        S_LINE, S_TOK, S_PLAIN, S_PCOLON, S_DQ, S_DQE, S_SQ, S_SQQ,
        S_AFTERQ, S_COMMENT, S_DASH1, S_SEQCOL, S_DASH2, S_DASH3, S_EOF
    } state_t;

    state_t          state, n_state;
    logic [OFFW-1:0] off;
    logic [7:0]      col;
    logic [7:0]      flow, n_flow;
    logic            has_content, n_has_content;
    logic            dedenting, n_dedenting;
    logic            prev_space, n_prev_space;
    logic            dash_col0, n_dash_col0;
    logic [OFFW-1:0] start, n_start, lastns, n_lastns, colon_off, n_colon_off, qend, n_qend;
    logic [1:0]      pend_style, n_pend_style;
    logic [LENW-1:0] pend_len, n_pend_len;
    logic            vnl;          // the virtual newline after in_last is pending
    logic            eof;          // the virtual newline has been consumed

    logic [7:0]      stk [DEPTH];
    logic [SPW-1:0]  sp;
    logic [7:0]      top;
    logic [IDXW-1:0] sp_m1;

    logic            go, have_char, consume, emit, push, pop, restart;
    logic [7:0]      c;
    logic [3:0]      e_type;
    logic [1:0]      e_style;
    logic [OFFW-1:0] e_off;
    logic [LENW-1:0] e_len;
    logic            is_space, is_fclose, is_unsup, stack_full;
    logic [LENW-1:0] plain_len, off_len, qend_len;

    assign go         = !out_valid || out_ready;
    assign have_char  = vnl || (in_valid && !eof);
    assign c          = vnl ? 8'h0A : in_data;
    assign sp_m1      = IDXW'(sp - 1'b1);
    assign top        = (sp == '0) ? 8'd0 : stk[sp_m1];
    assign stack_full = (sp == SPW'(DEPTH)) || (col == 8'hFF);
    assign is_space   = (c == 8'h20) || (c == 8'h09) || (c == 8'h0D);
    assign is_fclose  = (flow != 8'd0) && ((c == ",") || (c == "]") || (c == "}"));
    assign is_unsup   = (c == "&") || (c == "*") || (c == "!") || (c == "|") || (c == ">") ||
                        (c == "%") || (c == "@") || (c == "`") || (c == "?");
    assign plain_len  = LENW'(lastns - start + 1'b1);
    assign off_len    = LENW'(off - start);
    assign qend_len   = LENW'(qend - start);
    assign in_ready   = consume && !vnl;

    always_comb begin
        n_state = state;           n_flow = flow;             n_has_content = has_content;
        n_dedenting = dedenting;   n_prev_space = prev_space; n_dash_col0 = dash_col0;
        n_start = start;           n_lastns = lastns;         n_colon_off = colon_off;
        n_qend = qend;             n_pend_style = pend_style; n_pend_len = pend_len;
        consume = 1'b0; emit = 1'b0; push = 1'b0; pop = 1'b0; restart = 1'b0;
        e_type = T_EOF; e_style = ST_PLAIN; e_off = off; e_len = '0;

        if (go) begin
            if (state == S_EOF) begin
                emit = 1'b1;
                if (sp != '0) begin
                    pop = 1'b1; e_type = T_DEDENT;
                end else begin
                    e_type = T_EOF; restart = 1'b1;
                end
            end else if (eof) begin
                n_state = S_EOF;
                if (state != S_LINE) begin
                    emit = 1'b1; e_type = T_UNSUPPORTED;
                end
            end else if (have_char) begin
                consume = 1'b1;
                case (state)
                    S_LINE: begin
                        if (c == 8'h20 || c == 8'h0D || c == 8'h0A) begin
                            // indentation or blank line
                        end else if (c == 8'h09) begin
                            emit = 1'b1; e_type = T_UNSUPPORTED; e_len = LENW'(1);
                        end else if (c == "#") begin
                            n_state = S_COMMENT; n_start = off;
                        end else if (col > top) begin
                            consume = 1'b0; n_state = S_TOK; n_dedenting = 1'b0; emit = 1'b1;
                            if (dedenting || stack_full) begin
                                e_type = T_UNSUPPORTED;
                            end else begin
                                push = 1'b1; e_type = T_INDENT; e_len = LENW'(col);
                            end
                        end else if (col == top) begin
                            consume = 1'b0; n_state = S_TOK; n_dedenting = 1'b0;
                        end else begin
                            consume = 1'b0; pop = 1'b1; n_dedenting = 1'b1;
                            emit = 1'b1; e_type = T_DEDENT;
                        end
                    end
                    S_TOK: begin
                        if (is_space) begin
                            // separator
                        end else if (c == 8'h0A) begin
                            if (flow == 8'd0) begin
                                if (has_content) begin
                                    emit = 1'b1; e_type = T_NEWLINE;
                                end
                                n_has_content = 1'b0; n_state = S_LINE;
                            end
                        end else if (c == "#") begin
                            n_state = S_COMMENT; n_start = off;
                        end else if (c == "\"") begin
                            n_state = S_DQ; n_start = off + 1'b1;
                        end else if (c == "'") begin
                            n_state = S_SQ; n_start = off + 1'b1;
                        end else if (c == "{" || c == "[") begin
                            emit = 1'b1; e_type = (c == "{") ? T_LBRACE : T_LBRACK; e_len = LENW'(1);
                            n_has_content = 1'b1;
                            if (flow != 8'hFF) n_flow = flow + 8'd1;
                        end else if (c == "}" || c == "]") begin
                            emit = 1'b1; e_type = (c == "}") ? T_RBRACE : T_RBRACK; e_len = LENW'(1);
                            n_has_content = 1'b1;
                            if (flow != 8'd0) n_flow = flow - 8'd1;
                        end else if (c == "," && flow != 8'd0) begin
                            emit = 1'b1; e_type = T_COMMA; e_len = LENW'(1); n_has_content = 1'b1;
                        end else if (c == "-" && flow == 8'd0) begin
                            n_state = S_DASH1; n_start = off; n_dash_col0 = (col == 8'd0);
                        end else if (is_unsup) begin
                            emit = 1'b1; e_type = T_UNSUPPORTED; e_len = LENW'(1); n_has_content = 1'b1;
                        end else begin
                            n_state = S_PLAIN; n_start = off; n_lastns = off; n_prev_space = 1'b0;
                        end
                    end
                    S_PLAIN: begin
                        if (c == 8'h0A || (c == "#" && prev_space) || is_fclose) begin
                            consume = 1'b0; n_state = S_TOK; n_has_content = 1'b1;
                            emit = 1'b1; e_type = T_SCALAR; e_off = start; e_len = plain_len;
                        end else if (is_space) begin
                            n_prev_space = 1'b1;
                        end else if (c == ":") begin
                            n_state = S_PCOLON; n_colon_off = off;
                        end else begin
                            n_lastns = off; n_prev_space = 1'b0;
                        end
                    end
                    S_PCOLON: begin
                        if (is_space || c == 8'h0A || is_fclose) begin
                            consume = 1'b0; n_state = S_TOK; n_has_content = 1'b1;
                            emit = 1'b1; e_type = T_KEY; e_off = start; e_len = plain_len;
                        end else begin
                            consume = 1'b0; n_state = S_PLAIN; n_lastns = colon_off; n_prev_space = 1'b0;
                        end
                    end
                    S_DQ: begin
                        if (c == "\\") begin
                            n_state = S_DQE;
                        end else if (c == "\"") begin
                            n_state = S_AFTERQ; n_pend_style = ST_DOUBLE; n_pend_len = off_len;
                        end
                    end
                    S_DQE: n_state = S_DQ;
                    S_SQ: begin
                        if (c == "'") begin
                            n_state = S_SQQ; n_qend = off;
                        end
                    end
                    S_SQQ: begin
                        if (c == "'") begin
                            n_state = S_SQ;
                        end else begin
                            consume = 1'b0; n_state = S_AFTERQ; n_pend_style = ST_SINGLE; n_pend_len = qend_len;
                        end
                    end
                    S_AFTERQ: begin
                        if (is_space) begin
                            // spaces between a closing quote and a colon
                        end else begin
                            emit = 1'b1; e_style = pend_style; e_off = start; e_len = pend_len;
                            n_has_content = 1'b1; n_state = S_TOK;
                            if (c == ":") begin
                                e_type = T_KEY;
                            end else begin
                                e_type = T_SCALAR; consume = 1'b0;
                            end
                        end
                    end
                    S_COMMENT: begin
                        if (c == 8'h0A) begin
                            consume = 1'b0; n_state = S_TOK;
                            emit = 1'b1; e_type = T_COMMENT; e_off = start; e_len = off_len;
                        end
                    end
                    S_DASH1: begin
                        if (c == 8'h20 || c == 8'h09 || c == 8'h0A || c == 8'h0D) begin
                            emit = 1'b1; e_type = T_SEQ_ITEM; e_off = start; e_len = LENW'(1);
                            n_has_content = 1'b1;
                            if (c == 8'h20 || c == 8'h09) begin
                                n_state = S_SEQCOL;
                            end else begin
                                n_state = S_TOK; consume = 1'b0;
                            end
                        end else if (c == "-" && dash_col0) begin
                            n_state = S_DASH2;
                        end else begin
                            consume = 1'b0; n_state = S_PLAIN; n_lastns = start; n_prev_space = 1'b0;
                        end
                    end
                    S_SEQCOL: begin
                        if (c == 8'h20 || c == 8'h09) begin
                            // spaces after "-"
                        end else if (c == 8'h0A || c == 8'h0D || c == "#") begin
                            consume = 1'b0; n_state = S_TOK;
                        end else begin
                            consume = 1'b0; n_state = S_TOK; emit = 1'b1;
                            if (stack_full) begin
                                e_type = T_UNSUPPORTED;
                            end else begin
                                push = 1'b1; e_type = T_INDENT; e_len = LENW'(col);
                            end
                        end
                    end
                    S_DASH2: begin
                        if (c == "-") begin
                            n_state = S_DASH3;
                        end else begin
                            consume = 1'b0; n_state = S_PLAIN; n_lastns = start + 1'b1; n_prev_space = 1'b0;
                        end
                    end
                    S_DASH3: begin
                        consume = 1'b0;
                        if (is_space || c == 8'h0A) begin
                            n_state = S_TOK;
                            emit = 1'b1; e_type = T_DOC_START; e_off = start; e_len = LENW'(3);
                        end else begin
                            n_state = S_PLAIN; n_lastns = start + OFFW'(2); n_prev_space = 1'b0;
                        end
                    end
                    default: n_state = S_LINE;
                endcase
            end
        end
    end

    always_ff @(posedge clk) begin
        if (rst) begin
            state <= S_LINE; off <= '0; col <= '0; flow <= '0; has_content <= 1'b0;
            dedenting <= 1'b0; prev_space <= 1'b0; dash_col0 <= 1'b0; sp <= '0;
            vnl <= 1'b0; eof <= 1'b0; out_valid <= 1'b0;
            start <= '0; lastns <= '0; colon_off <= '0; qend <= '0;
            pend_style <= ST_PLAIN; pend_len <= '0;
            out_type <= T_EOF; out_style <= ST_PLAIN; out_off <= '0; out_len <= '0;
        end else begin
            state <= n_state;           flow <= n_flow;             has_content <= n_has_content;
            dedenting <= n_dedenting;   prev_space <= n_prev_space; dash_col0 <= n_dash_col0;
            start <= n_start;           lastns <= n_lastns;         colon_off <= n_colon_off;
            qend <= n_qend;             pend_style <= n_pend_style; pend_len <= n_pend_len;

            if (push) begin
                stk[sp[IDXW-1:0]] <= col;
                sp <= sp + 1'b1;
            end else if (pop) begin
                sp <= sp - 1'b1;
            end

            if (consume) begin
                if (vnl) begin
                    vnl <= 1'b0;
                    eof <= 1'b1;
                end else begin
                    off <= off + 1'b1;
                    col <= (c == 8'h0A) ? 8'd0 : ((col == 8'hFF) ? col : col + 8'd1);
                    vnl <= in_last;
                end
            end

            if (emit) begin
                out_valid <= 1'b1;
                out_type  <= e_type;
                out_style <= e_style;
                out_off   <= e_off;
                out_len   <= e_len;
            end else if (out_ready) begin
                out_valid <= 1'b0;
            end

            if (restart) begin
                state <= S_LINE; off <= '0; col <= '0; flow <= '0; eof <= 1'b0;
                has_content <= 1'b0; dedenting <= 1'b0;
            end
        end
    end
endmodule
