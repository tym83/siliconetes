// rtc: real-time clock and lease-expiry comparator table.
// The clock counts sub-second ticks (one every SUB_DIV cycles) and seconds (SUB_PER_SEC ticks).
// Each table entry holds (lease id, expiry time). When the clock reaches an armed entry's expiry,
// the entry is disarmed and an EXPIRED event {index, lease id, time} leaves on a valid/ready stream.
// This is how object leases (coordination.k8s.io Lease) and node heartbeats time out in hardware.

module rtc #(
  parameter SUB_DIV     = 4,    // clock cycles per sub-second tick
  parameter SUB_PER_SEC = 16,   // sub-second ticks per second
  parameter SUBW        = 4,    // width of the sub-second counter, 2**SUBW >= SUB_PER_SEC
  parameter NLEASE      = 4,    // comparator table entries
  parameter IDXW        = 2,    // index width, 2**IDXW >= NLEASE
  parameter IDW         = 16    // lease id width
) (
  input  logic            clk,
  input  logic            rst,
  // set the time
  input  logic            set_valid,
  input  logic [31:0]     set_sec,
  input  logic [SUBW-1:0] set_sub,
  // current time
  output logic [31:0]     now_sec,
  output logic [SUBW-1:0] now_sub,
  output logic            tick_sub,       // one-cycle pulse per sub-second tick
  output logic            tick_sec,       // one-cycle pulse per second
  // lease table write: arm or renew (ls_arm=1) or cancel (ls_arm=0)
  input  logic            ls_we,
  input  logic [IDXW-1:0] ls_idx,
  input  logic            ls_arm,
  input  logic [IDW-1:0]  ls_id,
  input  logic [31:0]     ls_exp_sec,
  input  logic [SUBW-1:0] ls_exp_sub,
  output logic [NLEASE-1:0] lease_armed,
  // EXPIRED events
  output logic            exp_valid,
  input  logic            exp_ready,
  output logic [IDXW-1:0] exp_idx,
  output logic [IDW-1:0]  exp_id,
  output logic [31:0]     exp_sec,
  output logic [SUBW-1:0] exp_sub
);
  localparam DIVW = (SUB_DIV > 1) ? $clog2(SUB_DIV) : 1;

  logic [DIVW-1:0] div_cnt;
  logic [IDW-1:0]       t_id  [0:NLEASE-1];
  logic [31+SUBW:0]     t_exp [0:NLEASE-1];
  logic [31+SUBW:0]     now;
  logic [NLEASE-1:0]    fired;
  logic                 any_fired;
  logic [IDXW-1:0]      first;

  assign now = {now_sec, now_sub};

  // Prescaler and time counters.
  always_ff @(posedge clk) begin
    if (rst) begin
      div_cnt  <= '0;
      now_sec  <= 32'd0;
      now_sub  <= '0;
      tick_sub <= 1'b0;
      tick_sec <= 1'b0;
    end else begin
      tick_sub <= 1'b0;
      tick_sec <= 1'b0;
      if (set_valid) begin
        now_sec <= set_sec;
        now_sub <= set_sub;
        div_cnt <= '0;
      end else if (div_cnt == DIVW'(SUB_DIV - 1)) begin
        div_cnt  <= '0;
        tick_sub <= 1'b1;
        if (now_sub == SUBW'(SUB_PER_SEC - 1)) begin
          now_sub  <= '0;
          now_sec  <= now_sec + 32'd1;
          tick_sec <= 1'b1;
        end else begin
          now_sub <= now_sub + 1'b1;
        end
      end else begin
        div_cnt <= div_cnt + 1'b1;
      end
    end
  end

  // Parallel comparators and a lowest-index priority encoder.
  always_comb begin
    any_fired = 1'b0;
    first     = '0;
    for (int i = 0; i < NLEASE; i++) begin
      fired[i] = lease_armed[i] && (now >= t_exp[i]);
    end
    for (int i = NLEASE - 1; i >= 0; i--) begin
      if (fired[i]) begin
        any_fired = 1'b1;
        first     = IDXW'(i);
      end
    end
  end

  always_ff @(posedge clk) begin
    if (rst) begin
      lease_armed <= '0;
      exp_valid   <= 1'b0;
      exp_idx     <= '0;
      exp_id      <= '0;
      exp_sec     <= 32'd0;
      exp_sub     <= '0;
      for (int i = 0; i < NLEASE; i++) begin
        t_id[i]  <= '0;
        t_exp[i] <= '0;
      end
    end else begin
      if (exp_valid && exp_ready) exp_valid <= 1'b0;
      // Capture one expired entry when the output register is free.
      if ((!exp_valid || exp_ready) && any_fired) begin
        exp_valid          <= 1'b1;
        exp_idx            <= first;
        exp_id             <= t_id[first];
        exp_sec            <= now_sec;
        exp_sub            <= now_sub;
        lease_armed[first] <= 1'b0;
      end
      // A table write in the same cycle wins over the disarm (renewal re-arms).
      if (ls_we) begin
        lease_armed[ls_idx] <= ls_arm;
        t_id[ls_idx]        <= ls_id;
        t_exp[ls_idx]       <= {ls_exp_sec, ls_exp_sub};
      end
    end
  end
endmodule
