// xbus_ltssm: per-slot presence debouncer and link-training state machine of the expansion bus.
// Modelled on the PCIe LTSSM (Detect -> Polling -> Configuration -> L0, Recovery on errors),
// with symbols instead of ordered sets: 0 EI electrical idle, 1 TS1, 2 TS2, 3 IDL, 4 ERR.
// A link stays "up" in L0 and Recovery; it goes down only when the machine falls back to Detect
// (presence lost, or Polling/Configuration/Recovery timed out).

module xbus_ltssm #(
  parameter DEB = 8,    // presence must be stable this many cycles
  parameter NTS = 8,    // consecutive training symbols needed to advance
  parameter TO  = 64    // cycles before a training state gives up
) (
  input  logic       clk,
  input  logic       rst,
  input  logic       prsnt_n,     // PRSNT#, asynchronous, active low
  input  logic       retrain,     // software request: go to Recovery from L0
  input  logic [2:0] rx_sym,      // symbol from the card
  output logic [2:0] tx_sym,      // symbol to the card
  output logic [2:0] state,
  output logic       present,     // debounced presence
  output logic       link_up,     // L0 or Recovery
  output logic       l0,
  output logic [7:0] n_recovery,  // saturating count of Recovery entries
  output logic [7:0] n_timeout    // saturating count of training timeouts
);
  localparam [2:0] S_EI = 3'd0, S_TS1 = 3'd1, S_TS2 = 3'd2, S_IDL = 3'd3, S_ERR = 3'd4;
  localparam [2:0] DETECT = 3'd0, POLLING = 3'd1, CONFIG = 3'd2, L0 = 3'd3, RECOVERY = 3'd4;
  localparam DW = $clog2(DEB + 1);
  localparam CW = $clog2(NTS + 1);
  localparam TW = $clog2(TO + 1);

  // ---------------- presence: 2-flop synchronizer and debouncer ----------------
  logic [1:0]    sync;
  logic [DW-1:0] dcnt;
  always_ff @(posedge clk) begin
    if (rst) begin
      sync    <= 2'b00;
      dcnt    <= '0;
      present <= 1'b0;
    end else begin
      sync <= {sync[0], !prsnt_n};
      if (sync[1] == present) dcnt <= '0;
      else if (dcnt == DW'(DEB - 1)) begin
        present <= sync[1];
        dcnt    <= '0;
      end else dcnt <= dcnt + 1'b1;
    end
  end

  // ---------------- training ----------------
  logic          rphase;   // Recovery: 0 = RcvrLock (TS1), 1 = RcvrCfg (TS2)
  logic [CW-1:0] cnt;
  logic [TW-1:0] tmr;
  logic          match;

  always_comb begin
    case (state)
      POLLING:  tx_sym = S_TS1;
      CONFIG:   tx_sym = S_TS2;
      L0:       tx_sym = S_IDL;
      RECOVERY: tx_sym = rphase ? S_TS2 : S_TS1;
      default:  tx_sym = S_EI;
    endcase
    case (state)
      POLLING:  match = (rx_sym == S_TS1) || (rx_sym == S_TS2);
      CONFIG:   match = (rx_sym == S_TS2);
      RECOVERY: match = rphase ? (rx_sym == S_TS2) : ((rx_sym == S_TS1) || (rx_sym == S_TS2));
      default:  match = 1'b0;
    endcase
  end

  assign link_up = (state == L0) || (state == RECOVERY);
  assign l0      = (state == L0);

  always_ff @(posedge clk) begin
    if (rst) begin
      state      <= DETECT;
      rphase     <= 1'b0;
      cnt        <= '0;
      tmr        <= '0;
      n_recovery <= 8'd0;
      n_timeout  <= 8'd0;
    end else if (!present) begin
      state <= DETECT;
      cnt   <= '0;
      tmr   <= '0;
    end else begin
      cnt <= match ? cnt + 1'b1 : '0;
      tmr <= tmr + 1'b1;
      case (state)
        DETECT: begin
          state <= POLLING;
          cnt   <= '0;
          tmr   <= '0;
        end
        POLLING, CONFIG, RECOVERY: begin
          if (match && cnt == CW'(NTS - 1)) begin
            cnt <= '0;
            tmr <= '0;
            if (state == POLLING) state <= CONFIG;
            else if (state == RECOVERY && !rphase) rphase <= 1'b1;
            else state <= L0;
          end else if (tmr == TW'(TO - 1)) begin
            state <= DETECT;
            if (n_timeout != 8'hFF) n_timeout <= n_timeout + 8'd1;
          end
        end
        L0: begin
          tmr <= '0;
          if (retrain || rx_sym == S_EI || rx_sym == S_ERR || rx_sym == S_TS1) begin
            state  <= RECOVERY;
            rphase <= 1'b0;
            cnt    <= '0;
            if (n_recovery != 8'hFF) n_recovery <= n_recovery + 8'd1;
          end
        end
        default: state <= DETECT;
      endcase
    end
  end
endmodule
