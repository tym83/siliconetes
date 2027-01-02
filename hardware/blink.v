// First bitstream for every board: the four user LEDs count with the 25 MHz oscillator.
module blink (input CLK25, output LED0, output LED1, output LED2, output LED3);
  reg [26:0] c = 0;
  always @(posedge CLK25) c <= c + 1;
  assign {LED3, LED2, LED1, LED0} = c[26:23];
endmodule
