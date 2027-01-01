// devdisc: device discovery for the expansion bus.
// When a slot reaches L0, devdisc reads the card's identity over type-0 configuration requests:
// vendor and device ID, class code, BAR sizes (write all-ones, read back, restore), the
// capability list, and the card-contract capability (vendor-specific capability 0x09 with
// signature 0xC5) that names the card's function class, the Kubernetes API groups it serves and
// its firmware version. It then emits a device descriptor record on a valid/ready stream.
// When an attached slot's link goes down it emits a REMOVED record.
//
// Descriptor record, 32-bit beats, desc_last on the final beat:
//   beat 0  [31:28] type (1 ADDED, 2 REMOVED, 3 ENUM_FAILED) [27:24] slot [23:20] capability count
//           [19:16] function class [15:12] API group count        (REMOVED/ENUM_FAILED end here)
//   beat 1  {device ID, vendor ID}          beat 2  {class code, revision}
//   beat 3  BAR0 size in bytes              beat 4  BAR1 size in bytes
//   beat 5  capability IDs 0..3 (ID 0 in [7:0])   beat 6  capability IDs 4..7
//   beat 7  contract {firmware version, API group count, function class}
//   beat 8  API groups 0,1   beat 9  API groups 2,3   (group entry = {max ver4, min ver4, group8})

module devdisc #(
  parameter NSLOT = 4,
  parameter SW    = 2     // slot index width
) (
  input  logic             clk,
  input  logic             rst,
  input  logic [NSLOT-1:0] link_l0,     // slot link in L0
  input  logic [NSLOT-1:0] link_up,     // slot link in L0 or Recovery
  // configuration request port (to the transaction engine)
  output logic             op_valid,
  input  logic             op_ready,
  output logic [SW-1:0]    op_slot,
  output logic             op_wr,
  output logic [7:0]       op_addr,     // byte address in configuration space
  output logic [31:0]      op_wdata,
  input  logic             op_done,
  input  logic [31:0]      op_rdata,
  input  logic             op_err,
  // descriptor stream
  output logic             desc_valid,
  input  logic             desc_ready,
  output logic [31:0]      desc_data,
  output logic             desc_last,
  output logic [NSLOT-1:0] attached
);
  typedef enum logic [1:0] {D_IDLE, D_ISSUE, D_WAIT, D_EMIT} dstate_t;
  localparam [3:0] ST_VID = 4'd0, ST_CLS = 4'd1, ST_STS = 4'd2, ST_CPTR = 4'd3,
                   ST_B0R = 4'd4, ST_B0W = 4'd5, ST_B0S = 4'd6, ST_B0X = 4'd7,
                   ST_B1R = 4'd8, ST_B1W = 4'd9, ST_B1S = 4'd10, ST_B1X = 4'd11,
                   ST_CAP = 4'd12, ST_CC1 = 4'd13, ST_CC2 = 4'd14, ST_CC3 = 4'd15;
  localparam [3:0] T_ADDED = 4'd1, T_REMOVED = 4'd2, T_FAILED = 4'd3;

  dstate_t          st;
  logic [3:0]       step;
  logic [NSLOT-1:0] failed;
  logic [3:0]       dtype;
  logic [3:0]       beat;
  // collected record
  logic [31:0] id, cls, orig, bar0_sz, bar1_sz, contract, groups01, groups23;
  logic [7:0]  ptr, next;
  logic [3:0]  ncaps;
  logic [63:0] capids;

  // Slot selection: removals first, then new links, lowest index first.
  logic [NSLOT-1:0] rm_mask, new_mask;
  logic             rm_any, new_any;
  logic [SW-1:0]    rm_slot, new_slot;
  assign rm_mask  = attached & ~link_up;
  assign new_mask = link_l0 & ~attached & ~failed;
  always_comb begin
    rm_any = 1'b0; new_any = 1'b0; rm_slot = '0; new_slot = '0;
    for (int i = NSLOT - 1; i >= 0; i--) begin
      if (rm_mask[i])  begin rm_any  = 1'b1; rm_slot  = SW'(i); end
      if (new_mask[i]) begin new_any = 1'b1; new_slot = SW'(i); end
    end
  end

  // Request for the current step.
  always_comb begin
    op_wr    = 1'b0;
    op_wdata = 32'd0;
    case (step)
      ST_VID:  op_addr = 8'h00;
      ST_CLS:  op_addr = 8'h08;
      ST_STS:  op_addr = 8'h04;
      ST_CPTR: op_addr = 8'h34;
      ST_B0R, ST_B0S: op_addr = 8'h10;
      ST_B0W, ST_B0X: op_addr = 8'h10;
      ST_B1R, ST_B1S: op_addr = 8'h14;
      ST_B1W, ST_B1X: op_addr = 8'h14;
      ST_CAP:  op_addr = ptr;
      ST_CC1:  op_addr = ptr + 8'd4;
      ST_CC2:  op_addr = ptr + 8'd8;
      default: op_addr = ptr + 8'd12;
    endcase
    if (step == ST_B0W || step == ST_B1W) begin op_wr = 1'b1; op_wdata = 32'hFFFFFFFF; end
    if (step == ST_B0X || step == ST_B1X) begin op_wr = 1'b1; op_wdata = orig; end
  end
  assign op_valid = (st == D_ISSUE);

  // BAR size from the all-ones readback; the low four bits are type flags.
  function automatic [31:0] bar_size(input [27:0] rb);
    bar_size = (rb == 28'd0) ? 32'd0 : (~{rb, 4'h0} + 32'd1);
  endfunction

  // Walk on to the next capability or finish.
  function automatic [3:0] after_caps(input [7:0] p, input [3:0] n);
    after_caps = (p >= 8'h40 && n < 4'd8) ? ST_CAP : ST_VID;   // ST_VID here means "emit"
  endfunction

  always_comb begin
    case (beat)
      4'd0: desc_data = {dtype, 4'(op_slot), ncaps, contract[3:0], contract[11:8], 12'd0};
      4'd1: desc_data = id;
      4'd2: desc_data = cls;
      4'd3: desc_data = bar0_sz;
      4'd4: desc_data = bar1_sz;
      4'd5: desc_data = capids[31:0];
      4'd6: desc_data = capids[63:32];
      4'd7: desc_data = contract;
      4'd8: desc_data = groups01;
      default: desc_data = groups23;
    endcase
  end
  assign desc_valid = (st == D_EMIT);
  assign desc_last  = (dtype != T_ADDED) || (beat == 4'd9);

  // Next step after a successful request (ST_VID as a next step means "emit the record").
  logic [3:0] nstep;
  always_comb begin
    nstep = step + 4'd1;
    case (step)
      ST_STS:  if (!op_rdata[20]) nstep = ST_B0R;                 // no capability list
      ST_B1X:  nstep = after_caps(ptr, ncaps);
      ST_CAP:  if (op_rdata[7:0] == 8'h09 && op_rdata[31:24] == 8'hC5) nstep = ST_CC1;
               else nstep = after_caps({op_rdata[15:10], 2'b00}, ncaps + 4'd1);
      ST_CC3:  nstep = after_caps(next, ncaps);
      default: ;
    endcase
  end

  always_ff @(posedge clk) begin
    if (rst) begin
      st <= D_IDLE; step <= ST_VID; op_slot <= '0; failed <= '0; attached <= '0;
      dtype <= T_ADDED; beat <= 4'd0;
      id <= '0; cls <= '0; orig <= '0; bar0_sz <= '0; bar1_sz <= '0;
      contract <= '0; groups01 <= '0; groups23 <= '0;
      ptr <= '0; next <= '0; ncaps <= '0; capids <= '0;
    end else begin
      failed <= failed & link_up;
      case (st)
        D_IDLE: begin
          beat <= 4'd0;
          if (rm_any) begin
            op_slot <= rm_slot; dtype <= T_REMOVED; ncaps <= 4'd0; contract <= '0;
            st <= D_EMIT;
          end else if (new_any) begin
            op_slot <= new_slot; dtype <= T_ADDED; step <= ST_VID;
            id <= '0; cls <= '0; bar0_sz <= '0; bar1_sz <= '0; contract <= '0;
            groups01 <= '0; groups23 <= '0; ptr <= '0; ncaps <= '0; capids <= '0;
            st <= D_ISSUE;
          end
        end
        D_ISSUE: if (op_ready) st <= D_WAIT;
        D_WAIT: if (op_done) begin
          if (op_err || (step == ST_VID && op_rdata[15:0] == 16'hFFFF)) begin
            // A vanished link ends quietly (the slot will be seen again); a live card that
            // does not answer properly is reported once as ENUM_FAILED.
            if (link_up[op_slot]) begin
              dtype <= T_FAILED; ncaps <= 4'd0; contract <= '0; st <= D_EMIT;
            end else st <= D_IDLE;
            for (int i = 0; i < NSLOT; i++) if (op_slot == SW'(i)) failed[i] <= 1'b1;
          end else begin
            case (step)
              ST_VID: id  <= op_rdata;
              ST_CLS: cls <= op_rdata;
              ST_CPTR: ptr <= {op_rdata[7:2], 2'b00};
              ST_B0R, ST_B1R: orig <= op_rdata;
              ST_B0S: bar0_sz <= bar_size(op_rdata[31:4]);
              ST_B1S: bar1_sz <= bar_size(op_rdata[31:4]);
              ST_CAP: begin
                for (int k = 0; k < 8; k++)
                  if (ncaps == 4'(k)) capids[8*k +: 8] <= op_rdata[7:0];
                ncaps <= ncaps + 4'd1;
                next  <= {op_rdata[15:10], 2'b00};
                if (!(op_rdata[7:0] == 8'h09 && op_rdata[31:24] == 8'hC5))
                  ptr <= {op_rdata[15:10], 2'b00};
              end
              ST_CC1: contract <= op_rdata;
              ST_CC2: groups01 <= op_rdata;
              ST_CC3: begin
                groups23 <= op_rdata;
                ptr      <= next;
              end
              default: ;
            endcase
            step <= nstep;
            st   <= (nstep == ST_VID) ? D_EMIT : D_ISSUE;
          end
        end
        default: if (desc_ready) begin                             // D_EMIT
          beat <= beat + 4'd1;
          if (desc_last) begin
            st <= D_IDLE;
            for (int i = 0; i < NSLOT; i++) if (op_slot == SW'(i)) begin
              if (dtype == T_ADDED)   attached[i] <= 1'b1;
              if (dtype == T_REMOVED) attached[i] <= 1'b0;
            end
          end
        end
      endcase
    end
  end
endmodule
