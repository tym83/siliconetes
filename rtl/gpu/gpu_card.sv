// gpu_card: synthesizable model of a GPU "device card" for an xbus slot.
// The card answers link training, exposes a type-0 configuration space (NVIDIA 0x10DE,
// GH100 [H100 SXM5 80GB] 0x2330, class 0x0302 3D controller) with a PCIe capability, MSI-X and
// the card-contract capability (function class = device, serves resource.k8s.io for DRA),
// and implements BAR0 management registers: memory size, MIG partitioning, temperature,
// ECC counters and an Xid-like fault code. A fault-injection port drives tests.
//
// Slot link symbols (xbus model, not a PHY): 0 EI electrical idle, 1 TS1, 2 TS2, 3 IDL, 4 ERR.

module gpu_card #(
  parameter [15:0] DEVICE_ID     = 16'h2330,  // GH100 [H100 SXM5 80GB]
  parameter [15:0] FW_VERSION    = 16'h0102,
  parameter        START_PRESENT = 1,
  parameter        RAMP_DIV      = 4,         // cycles per 1 C step of a temperature ramp
  parameter        MIG_LAT       = 16         // cycles to repartition MIG
) (
  input  logic        clk,
  input  logic        rst,
  // slot: presence and link
  output logic        prsnt_n,
  input  logic [2:0]  h2c_sym,
  output logic [2:0]  c2h_sym,
  // slot: requests from the host (cfg: req_type=0, req_addr[7:2] dword; mem: req_type=1, absolute)
  input  logic        req_valid,
  output logic        req_ready,
  input  logic        req_type,
  input  logic        req_wr,
  input  logic [31:0] req_addr,
  input  logic [31:0] req_wdata,
  output logic        cpl_valid,
  output logic [31:0] cpl_data,
  output logic        cpl_ur,        // unsupported request: no BAR claimed the address
  // sideband to the event fabric (models the MSI-X fault vector)
  output logic        fault_irq,
  output logic [7:0]  xid_code,
  // fault injection (tests): 1 temp ramp to arg, 2 ECC storm of arg[14:0] SBE (+DBE if arg[15]),
  // 3 Xid arg[7:0], 4 fall off the bus, 5 surprise removal, 6 insertion, 7 link errors for arg cycles
  input  logic        fi_valid,
  input  logic [2:0]  fi_op,
  input  logic [15:0] fi_arg
);
  localparam [2:0] S_EI = 3'd0, S_TS1 = 3'd1, S_IDL = 3'd3, S_ERR = 3'd4;  // TS2 (2) is echoed as is
  localparam [7:0] T_IDLE = 8'd35, T_SLOWDOWN = 8'd87, T_SHUTDOWN = 8'd92;
  localparam [7:0] XID_DBE = 8'd48, XID_OFF_BUS = 8'd79;
  localparam RDW = (RAMP_DIV > 1) ? $clog2(RAMP_DIV) : 1;
  localparam MLW = $clog2(MIG_LAT + 1);

  // ---------------- card state ----------------
  logic        present, dead, link_up;
  logic [15:0] lerr_cnt;
  logic [2:0]  cmd;            // command register: [0] io, [1] memory space, [2] bus master
  logic [7:0]  bar0_hi;        // BAR0[31:24], 16 MiB
  logic [3:0]  bar1_hi;        // BAR1[31:28], 256 MiB prefetchable
  logic [1:0]  msix_ctl;       // [1] enable, [0] function mask
  logic [7:0]  temp, temp_tgt;
  logic [RDW-1:0] ramp_cnt;
  logic [15:0] sbe_cnt, dbe_cnt, sbe_th;
  logic [14:0] storm_left;
  logic        storm_dbe;
  logic [7:0]  xid;
  logic [2:0]  mig_profile;
  logic [2:0]  mig_inst;
  logic        mig_err;
  logic [MLW-1:0] mig_busy;
  logic [7:0]  irq_mask;
  logic [31:0] scratch [0:7]; // BAR1 aperture: 8 words mirrored across 256 MiB

  logic [7:0] status;
  assign status = {1'b0, mig_err, mig_busy != '0, xid != 8'd0, dbe_cnt != 16'd0,
                   sbe_cnt >= sbe_th, temp >= T_SHUTDOWN, temp >= T_SLOWDOWN};
  assign fault_irq = present && ((status & irq_mask) != 8'd0);
  assign xid_code  = xid;
  assign prsnt_n   = !present;

  // MIG profile -> instance count (H100 80GB: 1g.10gb x7, 2g.20gb x3, 3g.40gb x2, 4g.40gb x1, 7g.80gb x1).
  function automatic [2:0] mig_count(input [2:0] p);
    case (p)
      3'd0: mig_count = 3'd1;   // MIG disabled, whole GPU
      3'd1: mig_count = 3'd7;
      3'd2: mig_count = 3'd3;
      3'd3: mig_count = 3'd2;
      3'd4: mig_count = 3'd1;
      3'd7: mig_count = 3'd1;
      default: mig_count = 3'd0; // unsupported profile
    endcase
  endfunction

  // ---------------- configuration space read ----------------
  function automatic [31:0] cfg_read(input [5:0] dw);
    case (dw)
      6'h00: cfg_read = {DEVICE_ID, 16'h10DE};
      6'h01: cfg_read = {16'h0010, 13'd0, cmd};                  // status: capability list
      6'h02: cfg_read = {24'h030200, 8'hA1};                     // 3D controller, rev A1
      6'h04: cfg_read = {bar0_hi, 24'h000000};                   // 32-bit memory, non-prefetchable
      6'h05: cfg_read = {bar1_hi, 28'h0000008};                  // 32-bit memory, prefetchable
      6'h0D: cfg_read = 32'h00000040;                            // capabilities pointer
      6'h0F: cfg_read = 32'h000001FF;                            // INTA, no line assigned
      6'h10: cfg_read = 32'h00026010;                            // PCIe cap v2, endpoint, next 0x60
      6'h13: cfg_read = 32'h00000105;                            // link cap: 32 GT/s, x16
      6'h14: cfg_read = link_up ? 32'h01050000 : 32'h0;          // link status: speed 5, width 16
      6'h18: cfg_read = {msix_ctl, 14'd7, 16'h7011};             // MSI-X, 8 vectors, next 0x70
      6'h19: cfg_read = 32'h00F00000;                            // table in BAR0 at 0xF00000
      6'h1A: cfg_read = 32'h00F01000;                            // PBA in BAR0 at 0xF01000
      6'h1C: cfg_read = 32'hC5100009;                            // card contract, len 16, last cap
      6'h1D: cfg_read = {FW_VERSION, 8'd2, 8'd7};                // fw, 2 API groups, class device
      6'h1E: cfg_read = 32'h4431_7420;                           // metrics.k8s.io v1beta1..v1beta1,
                                                                 // resource.k8s.io v1beta1..v1
      default: cfg_read = 32'h0;
    endcase
  endfunction

  // ---------------- BAR decode ----------------
  logic        hit0, hit1;
  logic [23:0] off0;
  assign hit0 = cmd[1] && req_addr[31:24] == bar0_hi && bar0_hi != 8'h00;
  assign hit1 = cmd[1] && req_addr[31:28] == bar1_hi && bar1_hi != 4'h0;
  assign off0 = req_addr[23:0];

  function automatic [31:0] bar0_read(input [23:0] o);
    case (o)
      24'h000000: bar0_read = 32'h180000A1;                        // architecture id (GH100 class)
      24'h000004: bar0_read = 32'd81920;                           // memory size, MiB
      24'h000008: bar0_read = 32'd7;                               // max MIG slices
      24'h00000C: bar0_read = {mig_busy != '0, 23'd0, 1'b0, mig_inst, 1'b0, mig_profile};
      24'h000010: bar0_read = {24'd0, temp};
      24'h000014: bar0_read = {16'd0, sbe_cnt};
      24'h000018: bar0_read = {16'd0, dbe_cnt};
      24'h00001C: bar0_read = {24'd0, xid};
      24'h000020: bar0_read = {24'd0, status};
      24'h000024: bar0_read = {24'd0, irq_mask};
      24'h000028: bar0_read = {16'd0, sbe_th};
      default:    bar0_read = 32'h0;
    endcase
  endfunction

  logic accept;
  assign req_ready = present && !dead && link_up && !cpl_valid;
  assign accept    = req_valid && req_ready;

  always_ff @(posedge clk) begin
    if (rst || (fi_valid && fi_op == 3'd6)) begin
      present     <= (rst ? (START_PRESENT != 0) : 1'b1);
      dead        <= 1'b0;
      link_up     <= 1'b0;
      c2h_sym     <= S_EI;
      lerr_cnt    <= 16'd0;
      cmd         <= 3'd0;
      bar0_hi     <= 8'd0;
      bar1_hi     <= 4'd0;
      msix_ctl    <= 2'd0;
      temp        <= T_IDLE;
      temp_tgt    <= T_IDLE;
      ramp_cnt    <= '0;
      sbe_cnt     <= 16'd0;
      dbe_cnt     <= 16'd0;
      sbe_th      <= 16'd64;
      storm_left  <= 15'd0;
      storm_dbe   <= 1'b0;
      xid         <= 8'd0;
      mig_profile <= 3'd0;
      mig_inst    <= 3'd1;
      mig_err     <= 1'b0;
      mig_busy    <= '0;
      irq_mask    <= 8'h1F;
      cpl_valid   <= 1'b0;
      cpl_data    <= 32'd0;
      cpl_ur      <= 1'b0;
      for (int i = 0; i < 8; i++) scratch[i] <= 32'd0;
    end else begin
      // ---- link: echo the host's training symbols; IDL from the host means L0 ----
      if (!present || dead) begin
        c2h_sym <= S_EI;
        link_up <= 1'b0;
      end else begin
        c2h_sym <= (lerr_cnt != 16'd0) ? S_ERR : h2c_sym;
        if (h2c_sym == S_IDL) link_up <= 1'b1;
        else if (h2c_sym == S_EI || h2c_sym == S_TS1) link_up <= 1'b0;
      end
      if (lerr_cnt != 16'd0) lerr_cnt <= lerr_cnt - 16'd1;

      // ---- temperature ramp ----
      if (temp != temp_tgt) begin
        if (ramp_cnt == RDW'(RAMP_DIV - 1)) begin
          ramp_cnt <= '0;
          temp     <= (temp < temp_tgt) ? temp + 8'd1 : temp - 8'd1;
        end else ramp_cnt <= ramp_cnt + 1'b1;
      end

      // ---- ECC storm: one corrected error per cycle, then an optional double-bit error ----
      if (storm_left != 15'd0) begin
        storm_left <= storm_left - 15'd1;
        if (sbe_cnt != 16'hFFFF) sbe_cnt <= sbe_cnt + 16'd1;
      end else if (storm_dbe) begin
        storm_dbe <= 1'b0;
        dbe_cnt   <= dbe_cnt + 16'd1;
        xid       <= XID_DBE;
      end

      // ---- MIG repartitioning ----
      if (mig_busy != '0) begin
        mig_busy <= mig_busy - 1'b1;
        if (mig_busy == MLW'(1)) mig_inst <= mig_count(mig_profile);
      end

      // ---- requests ----
      cpl_valid <= 1'b0;
      if (accept) begin
        cpl_valid <= 1'b1;
        cpl_ur    <= 1'b0;
        cpl_data  <= 32'd0;
        if (!req_type) begin
          if (!req_wr) cpl_data <= cfg_read(req_addr[7:2]);
          else case (req_addr[7:2])
            6'h01: cmd      <= req_wdata[2:0];
            6'h04: bar0_hi  <= req_wdata[31:24];
            6'h05: bar1_hi  <= req_wdata[31:28];
            6'h18: msix_ctl <= req_wdata[31:30];
            default: ;
          endcase
        end else if (hit0) begin
          if (!req_wr) cpl_data <= bar0_read(off0);
          else case (off0)
            24'h00000C: if (mig_busy == '0) begin
              if (mig_count(req_wdata[2:0]) == 3'd0) mig_err <= 1'b1;
              else begin
                mig_err     <= 1'b0;
                mig_profile <= req_wdata[2:0];
                mig_inst    <= 3'd0;
                mig_busy    <= MLW'(MIG_LAT);
              end
            end
            24'h000014: sbe_cnt  <= 16'd0;                 // any write clears
            24'h000018: dbe_cnt  <= 16'd0;
            24'h00001C: xid      <= 8'd0;
            24'h000024: irq_mask <= req_wdata[7:0];
            24'h000028: sbe_th   <= req_wdata[15:0];
            default: ;
          endcase
        end else if (hit1) begin
          if (!req_wr) cpl_data <= scratch[req_addr[4:2]];
          else scratch[req_addr[4:2]] <= req_wdata;
        end else begin
          cpl_ur   <= 1'b1;
          cpl_data <= 32'hFFFFFFFF;
        end
      end

      // ---- fault injection ----
      if (fi_valid) case (fi_op)
        3'd1: temp_tgt <= fi_arg[7:0];
        3'd2: begin storm_left <= fi_arg[14:0]; storm_dbe <= fi_arg[15]; end
        3'd3: xid <= fi_arg[7:0];
        3'd4: begin dead <= 1'b1; xid <= XID_OFF_BUS; end
        3'd5: present <= 1'b0;
        3'd7: lerr_cnt <= fi_arg;
        default: ;
      endcase
    end
  end
endmodule
