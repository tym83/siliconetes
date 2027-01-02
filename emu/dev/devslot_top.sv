// devslot_top: emulation top for the GPU hot-plug scenario of one node. It wires the expansion
// bus (rtl/xbus, 4 slots), one GPU card (rtl/gpu) in slot 0 and the event fabric (rtl/evt).
// The card starts unplugged; insertion and faults come through the card's fault-injection port.
// Event fabric sources: 4 = xbus descriptor pending, 5 = GPU fault (MSI-X fault vector model).
// The firmware (pkg/devcard) uses the xbus configuration, window and memory ports, the descriptor
// stream and the event fabric's claim/complete registers, exactly as the RISC-V complex would.

module devslot_top (
  input  logic        clk,
  input  logic        rst,
  // GPU card fault injection (plug = op 6, surprise removal = op 5, see rtl/gpu/README.md)
  input  logic        fi_valid,
  input  logic [2:0]  fi_op,
  input  logic [15:0] fi_arg,
  // firmware configuration port
  input  logic        sw_valid,
  output logic        sw_ready,
  input  logic [1:0]  sw_slot,
  input  logic        sw_wr,
  input  logic [7:0]  sw_addr,
  input  logic [31:0] sw_wdata,
  output logic        sw_rvalid,
  // BAR window table
  input  logic        win_we,
  input  logic [1:0]  win_slot,
  input  logic        win_bar,
  input  logic        win_en,
  input  logic [11:0] win_base,
  input  logic [11:0] win_limit,
  // memory-mapped port
  input  logic        mm_valid,
  output logic        mm_ready,
  input  logic        mm_wr,
  input  logic [31:0] mm_addr,
  input  logic [31:0] mm_wdata,
  output logic        mm_rvalid,
  output logic [31:0] rsp_data,
  output logic        rsp_err,
  // descriptor stream
  output logic        desc_valid,
  input  logic        desc_ready,
  output logic [31:0] desc_data,
  output logic        desc_last,
  // event fabric register port
  input  logic        evt_valid,
  input  logic        evt_wr,
  input  logic [7:0]  evt_addr,
  input  logic [31:0] evt_wdata,
  output logic        evt_rvalid,
  output logic [31:0] evt_rdata,
  output logic        irq_cpu,
  // observation (harness trace only)
  output logic [2:0]  slot0_state,
  output logic        slot0_prsnt_n,
  output logic        slot0_present,
  output logic        slot0_link_up,
  output logic [3:0]  attached,
  output logic        slot0_cfg_req,    // a configuration request is accepted by the card this cycle
  output logic        gpu_fault_irq,
  output logic [7:0]  gpu_xid
);
  localparam NSLOT = 4;

  // slots 1-3 are empty and the link counters are not observed here
  /* verilator lint_off UNUSEDSIGNAL */

  logic [NSLOT-1:0]    prsnt_n, req_valid, req_ready, cpl_valid, cpl_ur;
  logic [3*NSLOT-1:0]  h2c_sym, c2h_sym, ltssm_state;
  logic [32*NSLOT-1:0] cpl_data;
  logic                req_type, req_wr;
  logic [31:0]         req_addr, req_wdata;
  logic [NSLOT-1:0]    present, link_up;
  logic [8*NSLOT-1:0]  n_recovery, n_timeout;
  logic                desc_irq;
  /* verilator lint_on UNUSEDSIGNAL */

  // empty slots 1-3: no card seated
  assign prsnt_n[NSLOT-1:1]        = '1;
  assign c2h_sym[3*NSLOT-1:3]      = '0;
  assign req_ready[NSLOT-1:1]      = '0;
  assign cpl_valid[NSLOT-1:1]      = '0;
  assign cpl_ur[NSLOT-1:1]         = '0;
  assign cpl_data[32*NSLOT-1:32]   = '0;

  xbus #(.NSLOT(NSLOT), .SW(2)) u_xbus (
    .clk(clk), .rst(rst),
    .prsnt_n(prsnt_n), .h2c_sym(h2c_sym), .c2h_sym(c2h_sym),
    .req_valid(req_valid), .req_ready(req_ready), .req_type(req_type), .req_wr(req_wr),
    .req_addr(req_addr), .req_wdata(req_wdata),
    .cpl_valid(cpl_valid), .cpl_data(cpl_data), .cpl_ur(cpl_ur),
    .retrain('0), .ltssm_state(ltssm_state), .present(present), .link_up(link_up),
    .n_recovery(n_recovery), .n_timeout(n_timeout),
    .sw_valid(sw_valid), .sw_ready(sw_ready), .sw_slot(sw_slot), .sw_wr(sw_wr), .sw_addr(sw_addr),
    .sw_wdata(sw_wdata), .sw_rvalid(sw_rvalid),
    .win_we(win_we), .win_slot(win_slot), .win_bar(win_bar), .win_en(win_en),
    .win_base(win_base), .win_limit(win_limit),
    .mm_valid(mm_valid), .mm_ready(mm_ready), .mm_wr(mm_wr), .mm_addr(mm_addr),
    .mm_wdata(mm_wdata), .mm_rvalid(mm_rvalid),
    .rsp_data(rsp_data), .rsp_err(rsp_err),
    .desc_valid(desc_valid), .desc_ready(desc_ready), .desc_data(desc_data), .desc_last(desc_last),
    .desc_irq(desc_irq), .attached(attached));

  gpu_card #(.DEVICE_ID(16'h2330), .START_PRESENT(0)) u_gpu (
    .clk(clk), .rst(rst),
    .prsnt_n(prsnt_n[0]), .h2c_sym(h2c_sym[2:0]), .c2h_sym(c2h_sym[2:0]),
    .req_valid(req_valid[0]), .req_ready(req_ready[0]), .req_type(req_type), .req_wr(req_wr),
    .req_addr(req_addr), .req_wdata(req_wdata),
    .cpl_valid(cpl_valid[0]), .cpl_data(cpl_data[31:0]), .cpl_ur(cpl_ur[0]),
    .fault_irq(gpu_fault_irq), .xid_code(gpu_xid),
    .fi_valid(fi_valid), .fi_op(fi_op), .fi_arg(fi_arg));

  logic [15:0] src;
  /* verilator lint_off UNUSEDSIGNAL */
  logic [15:0] pending;   // kick lines and pending bits: no hardware reconciler on this top
  logic [3:0]  kick;
  /* verilator lint_on UNUSEDSIGNAL */
  assign src = {10'd0, gpu_fault_irq, desc_irq, 4'd0};

  evt_fabric #(.NSRC(16), .NRECON(4)) u_evt (
    .clk(clk), .rst(rst), .src(src),
    .reg_valid(evt_valid), .reg_wr(evt_wr), .reg_addr(evt_addr), .reg_wdata(evt_wdata),
    .reg_rvalid(evt_rvalid), .reg_rdata(evt_rdata),
    .irq_cpu(irq_cpu), .kick(kick), .kick_ack('0), .pending(pending));

  assign slot0_state   = ltssm_state[2:0];
  assign slot0_prsnt_n = prsnt_n[0];
  assign slot0_present = present[0];
  assign slot0_link_up = link_up[0];
  assign slot0_cfg_req = req_valid[0] && req_ready[0] && !req_type;
endmodule
