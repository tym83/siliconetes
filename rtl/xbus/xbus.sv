// xbus: expansion bus of the Kubernetes computer (a simplified PCIe-like slot bus; a model of
// the protocol layers, not a PHY). Per slot: presence debouncing and link training
// (xbus_ltssm). Shared: one transaction engine that carries configuration and memory requests
// over the slot links, arbitrated between device discovery (devdisc), the firmware's
// configuration port and the memory-mapped BAR window port; the window table routes system
// addresses to slots with 1 MiB granularity.
//
// Slot link signals per slot s: prsnt_n[s], h2c_sym/c2h_sym (3-bit symbols), a request channel
// (req_valid[s]/req_ready[s] with broadcast req_type, req_wr, req_addr, req_wdata) and a
// completion channel (cpl_valid[s], cpl_data[s], cpl_ur[s]). Every request gets a completion.

module xbus #(
  parameter NSLOT  = 4,
  parameter SW     = 2,     // slot index width
  parameter DEB    = 8,     // presence debounce, cycles
  parameter NTS    = 8,     // training symbols per training step
  parameter TO     = 64,    // training timeout, cycles
  parameter TO_CPL = 64     // request timeout (no L0, no ready or no completion), cycles
) (
  input  logic               clk,
  input  logic               rst,
  // ---- slots ----
  input  logic [NSLOT-1:0]   prsnt_n,
  output logic [3*NSLOT-1:0] h2c_sym,
  input  logic [3*NSLOT-1:0] c2h_sym,
  output logic [NSLOT-1:0]   req_valid,
  input  logic [NSLOT-1:0]   req_ready,
  output logic               req_type,      // 0 configuration, 1 memory
  output logic               req_wr,
  output logic [31:0]        req_addr,
  output logic [31:0]        req_wdata,
  input  logic [NSLOT-1:0]   cpl_valid,
  input  logic [32*NSLOT-1:0] cpl_data,
  input  logic [NSLOT-1:0]   cpl_ur,
  // ---- link status ----
  input  logic [NSLOT-1:0]   retrain,
  output logic [3*NSLOT-1:0] ltssm_state,
  output logic [NSLOT-1:0]   present,
  output logic [NSLOT-1:0]   link_up,
  output logic [8*NSLOT-1:0] n_recovery,
  output logic [8*NSLOT-1:0] n_timeout,
  // ---- firmware configuration port ----
  input  logic               sw_valid,
  output logic               sw_ready,
  input  logic [SW-1:0]      sw_slot,
  input  logic               sw_wr,
  input  logic [7:0]         sw_addr,
  input  logic [31:0]        sw_wdata,
  output logic               sw_rvalid,     // completion of a configuration request
  // ---- BAR windows, programmed by firmware: addr[31:20] in [base, limit] goes to (slot, bar) ----
  input  logic               win_we,
  input  logic [SW-1:0]      win_slot,
  input  logic               win_bar,
  input  logic               win_en,
  input  logic [11:0]        win_base,
  input  logic [11:0]        win_limit,
  // ---- memory-mapped port into the windows ----
  input  logic               mm_valid,
  output logic               mm_ready,
  input  logic               mm_wr,
  input  logic [31:0]        mm_addr,
  input  logic [31:0]        mm_wdata,
  output logic               mm_rvalid,     // completion of a memory request
  // shared completion data for sw_rvalid and mm_rvalid
  output logic [31:0]        rsp_data,
  output logic               rsp_err,       // timeout, link down, unsupported request or no window
  // ---- device descriptors ----
  output logic               desc_valid,
  input  logic               desc_ready,
  output logic [31:0]        desc_data,
  output logic               desc_last,
  output logic               desc_irq,
  output logic [NSLOT-1:0]   attached
);
  // ---------------- per-slot link training ----------------
  logic [NSLOT-1:0] l0;
  genvar g;
  generate
    for (g = 0; g < NSLOT; g++) begin : g_slot
      xbus_ltssm #(.DEB(DEB), .NTS(NTS), .TO(TO)) u_ltssm (
        .clk(clk), .rst(rst), .prsnt_n(prsnt_n[g]), .retrain(retrain[g]),
        .rx_sym(c2h_sym[3*g +: 3]), .tx_sym(h2c_sym[3*g +: 3]), .state(ltssm_state[3*g +: 3]),
        .present(present[g]), .link_up(link_up[g]), .l0(l0[g]),
        .n_recovery(n_recovery[8*g +: 8]), .n_timeout(n_timeout[8*g +: 8]));
    end
  endgenerate

  // ---------------- device discovery ----------------
  logic          dd_valid, dd_ready, dd_wr, dd_done;
  logic [SW-1:0] dd_slot;
  logic [7:0]    dd_addr;
  logic [31:0]   dd_wdata;

  devdisc #(.NSLOT(NSLOT), .SW(SW)) u_devdisc (
    .clk(clk), .rst(rst), .link_l0(l0), .link_up(link_up),
    .op_valid(dd_valid), .op_ready(dd_ready), .op_slot(dd_slot), .op_wr(dd_wr),
    .op_addr(dd_addr), .op_wdata(dd_wdata), .op_done(dd_done), .op_rdata(rsp_data), .op_err(rsp_err),
    .desc_valid(desc_valid), .desc_ready(desc_ready), .desc_data(desc_data), .desc_last(desc_last),
    .attached(attached));
  assign desc_irq = desc_valid;

  // ---------------- window table ----------------
  localparam NWIN = 2 * NSLOT;
  logic [NWIN-1:0] w_en;
  logic [11:0]     w_base  [0:NWIN-1];
  logic [11:0]     w_limit [0:NWIN-1];
  logic            mm_hit;
  logic [SW-1:0]   mm_slot;
  always_comb begin
    mm_hit  = 1'b0;
    mm_slot = '0;
    for (int w = NWIN - 1; w >= 0; w--)
      if (w_en[w] && mm_addr[31:20] >= w_base[w] && mm_addr[31:20] <= w_limit[w]) begin
        mm_hit  = 1'b1;
        mm_slot = SW'(w >> 1);
      end
  end
  always_ff @(posedge clk) begin
    if (rst) begin
      w_en <= '0;
      for (int w = 0; w < NWIN; w++) begin w_base[w] <= '0; w_limit[w] <= '0; end
    end else if (win_we) begin
      for (int w = 0; w < NWIN; w++)
        if ({win_slot, win_bar} == (SW+1)'(w)) begin
          w_en[w] <= win_en; w_base[w] <= win_base; w_limit[w] <= win_limit;
        end
    end
  end

  // ---------------- transaction engine ----------------
  typedef enum logic [2:0] {E_IDLE, E_WAIT, E_REQ, E_CPL, E_DONE} estate_t;
  localparam TW = $clog2(TO_CPL + 1);
  estate_t       est;
  logic [1:0]    owner;          // 0 devdisc, 1 firmware cfg, 2 memory
  logic [SW-1:0] e_slot;
  logic [TW-1:0] tmr;
  logic          slot_l0, slot_up, slot_ready, slot_cpl, slot_ur;
  logic [31:0]   slot_data;

  always_comb begin
    slot_l0 = 1'b0; slot_up = 1'b0; slot_ready = 1'b0; slot_cpl = 1'b0; slot_ur = 1'b0;
    slot_data = 32'd0;
    for (int s = 0; s < NSLOT; s++) begin
      req_valid[s] = (est == E_REQ) && (e_slot == SW'(s));
      if (e_slot == SW'(s)) begin
        slot_l0    = l0[s];
        slot_up    = link_up[s];
        slot_ready = req_ready[s];
        slot_cpl   = cpl_valid[s];
        slot_ur    = cpl_ur[s];
        slot_data  = cpl_data[32*s +: 32];
      end
    end
  end

  assign dd_ready = (est == E_IDLE) && dd_valid;
  assign sw_ready = (est == E_IDLE) && !dd_valid && sw_valid;
  assign mm_ready = (est == E_IDLE) && !dd_valid && !sw_valid && mm_valid;
  assign dd_done   = (est == E_DONE) && owner == 2'd0;
  assign sw_rvalid = (est == E_DONE) && owner == 2'd1;
  assign mm_rvalid = (est == E_DONE) && owner == 2'd2;

  always_ff @(posedge clk) begin
    if (rst) begin
      est <= E_IDLE; owner <= 2'd0; e_slot <= '0; tmr <= '0;
      req_type <= 1'b0; req_wr <= 1'b0; req_addr <= 32'd0; req_wdata <= 32'd0;
      rsp_data <= 32'd0; rsp_err <= 1'b0;
    end else begin
      tmr <= tmr + 1'b1;
      case (est)
        E_IDLE: begin
          tmr <= '0;
          if (dd_valid) begin
            owner <= 2'd0; e_slot <= dd_slot; req_type <= 1'b0; req_wr <= dd_wr;
            req_addr <= {24'd0, dd_addr}; req_wdata <= dd_wdata; est <= E_WAIT;
          end else if (sw_valid) begin
            owner <= 2'd1; e_slot <= sw_slot; req_type <= 1'b0; req_wr <= sw_wr;
            req_addr <= {24'd0, sw_addr}; req_wdata <= sw_wdata; est <= E_WAIT;
          end else if (mm_valid) begin
            owner <= 2'd2; e_slot <= mm_slot; req_type <= 1'b1; req_wr <= mm_wr;
            req_addr <= mm_addr; req_wdata <= mm_wdata;
            if (mm_hit) est <= E_WAIT;
            else begin est <= E_DONE; rsp_data <= 32'hFFFFFFFF; rsp_err <= 1'b1; end
          end
        end
        E_WAIT, E_REQ, E_CPL: begin
          if (!slot_up || tmr == TW'(TO_CPL - 1)) begin
            // like PCIe, a request to a missing or dead device reads as all ones
            est <= E_DONE; rsp_data <= 32'hFFFFFFFF; rsp_err <= 1'b1;
          end else if (est == E_WAIT) begin
            if (slot_l0) begin est <= E_REQ; tmr <= '0; end
          end else if (est == E_REQ) begin
            if (slot_ready) begin est <= E_CPL; tmr <= '0; end
          end else if (slot_cpl) begin
            est <= E_DONE; rsp_data <= slot_data; rsp_err <= slot_ur;
          end
        end
        default: est <= E_IDLE;                                   // E_DONE: one-cycle pulse
      endcase
    end
  end
endmodule
