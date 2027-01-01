// evt_fabric: event and interrupt fabric of the Kubernetes computer.
// Watch-event match lines from the object store, expansion-bus descriptors, device-card faults,
// lease expiry and the console become interrupts here. Each source is routed either to the CPU
// complex through a PLIC-like claim/complete interface, or to one hardware reconciler as a
// level-triggered "kick" line that stays high while that reconciler has pending work.
//
// Register map (word addresses on the reg port, 32-bit data, read data one cycle later):
//   0x00+i  SRC_CFG[i]  [0] enable  [1] edge (1) / level (0)  [4:2] priority (0 = never to CPU)
//                       [10:8] target: 0 = CPU, r+1 = reconciler r
//   0x20    PENDING     pending bits (read only)
//   0x21    THRESHOLD   [2:0] CPU priority threshold: only priority > threshold interrupts
//   0x22    CLAIM       read: claim highest-priority CPU source, returns id = index+1 (0 = none)
//                       write: complete id
//   0x23    SOFT_SET    write: set pending bits by software (software kick)
//   0x24    RAW         current source input levels (read only)

module evt_fabric #(
  parameter NSRC   = 16,  // number of sources (<= 31)
  parameter NRECON = 4    // number of hardware reconcilers (<= 7)
) (
  input  logic              clk,
  input  logic              rst,
  input  logic [NSRC-1:0]   src,          // event lines
  // register port (CPU complex)
  input  logic              reg_valid,
  input  logic              reg_wr,
  input  logic [7:0]        reg_addr,
  input  logic [31:0]       reg_wdata,
  output logic              reg_rvalid,
  output logic [31:0]       reg_rdata,
  // outputs
  output logic              irq_cpu,      // external interrupt to the CPU complex
  output logic [NRECON-1:0] kick,         // level-triggered kick per reconciler
  input  logic [NRECON-1:0] kick_ack,     // reconciler took its pending events
  output logic [NSRC-1:0]   pending
);
  logic [NSRC-1:0] en, edge_mode, src_d, inservice;
  logic [2:0]      prio   [0:NSRC-1];
  logic [2:0]      target [0:NSRC-1];
  logic [2:0]      threshold;

  // Best CPU candidate: highest priority, then lowest index.
  logic [4:0] best_id;
  logic [2:0] best_prio;
  always_comb begin
    best_id   = 5'd0;
    best_prio = threshold;
    for (int i = NSRC - 1; i >= 0; i--) begin
      if (pending[i] && en[i] && target[i] == 3'd0 && prio[i] > threshold && prio[i] >= best_prio) begin
        best_prio = prio[i];
        best_id   = 5'(i + 1);
      end
    end
  end
  assign irq_cpu = best_id != 5'd0;

  always_comb begin
    for (int r = 0; r < NRECON; r++) begin
      kick[r] = 1'b0;
      for (int i = 0; i < NSRC; i++)
        if (pending[i] && en[i] && target[i] == 3'(r + 1)) kick[r] = 1'b1;
    end
  end

  logic rd_claim, wr_complete;
  assign rd_claim    = reg_valid && !reg_wr && reg_addr == 8'h22;
  assign wr_complete = reg_valid &&  reg_wr && reg_addr == 8'h22;

  // Read data mux.
  logic [31:0] rd_mux;
  always_comb begin
    case (reg_addr)
      8'h20:   rd_mux = 32'(pending);
      8'h21:   rd_mux = {29'd0, threshold};
      8'h22:   rd_mux = {27'd0, best_id};
      8'h24:   rd_mux = 32'(src);
      default: rd_mux = 32'd0;
    endcase
    for (int i = 0; i < NSRC; i++)
      if (reg_addr == 8'(i))
        rd_mux = {21'd0, target[i], 3'd0, prio[i], edge_mode[i], en[i]};
  end

  // Bits of reg_wdata above the used fields are ignored by design.
  /* verilator lint_off UNUSEDSIGNAL */
  logic unused_wdata;
  assign unused_wdata = ^reg_wdata;
  /* verilator lint_on UNUSEDSIGNAL */

  always_ff @(posedge clk) begin
    if (rst) begin
      en         <= '0;
      edge_mode  <= '0;
      src_d      <= '0;
      pending    <= '0;
      inservice  <= '0;
      threshold  <= 3'd0;
      reg_rvalid <= 1'b0;
      reg_rdata  <= 32'd0;
      for (int i = 0; i < NSRC; i++) begin
        prio[i]   <= 3'd0;
        target[i] <= 3'd0;
      end
    end else begin
      src_d      <= src;
      reg_rvalid <= reg_valid && !reg_wr;
      if (reg_valid && !reg_wr) reg_rdata <= rd_mux;
      if (reg_valid && reg_wr && reg_addr == 8'h21) threshold <= reg_wdata[2:0];
      for (int i = 0; i < NSRC; i++) begin
        // Gateway: an event sets pending unless the source is disabled or in service.
        if (en[i] && !inservice[i] && (edge_mode[i] ? (src[i] && !src_d[i]) : src[i]))
          pending[i] <= 1'b1;
        for (int r = 0; r < NRECON; r++)
          if (target[i] == 3'(r + 1) && kick_ack[r]) pending[i] <= 1'b0;
        if (reg_valid && reg_wr && reg_addr == 8'h23 && reg_wdata[i]) pending[i] <= 1'b1;
        // Claim clears pending and marks the source in service; complete ends service.
        if (rd_claim && best_id == 5'(i + 1)) begin
          pending[i]   <= 1'b0;
          inservice[i] <= 1'b1;
        end
        if (wr_complete && reg_wdata[4:0] == 5'(i + 1)) inservice[i] <= 1'b0;
        if (reg_valid && reg_wr && reg_addr == 8'(i)) begin
          en[i]        <= reg_wdata[0];
          edge_mode[i] <= reg_wdata[1];
          prio[i]      <= reg_wdata[4:2];
          target[i]    <= reg_wdata[10:8];
        end
      end
    end
  end
endmodule
