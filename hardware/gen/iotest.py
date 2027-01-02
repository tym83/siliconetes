"""Build an I/O test design that drives every constrained port of <board>.lpf, to check the pin plan with
Yosys + nextpnr-ecp5 (ball names, banks and the clock input must be legal for the device and package)."""
import re, sys
lpf, out = sys.argv[1], sys.argv[2]
ports = re.findall(r'LOCATE COMP "([^"]+)"', open(lpf).read())
outs = [p for p in ports if p != 'CLK25']
v = ['module top(input CLK25, output [%d:0] o);' % (len(outs) - 1),
     '  reg [25:0] c = 0;', '  always @(posedge CLK25) c <= c + 1;']
for i, p in enumerate(outs):
    v.append('  assign o[%d] = c[%d] ^ c[%d];' % (i, 10 + i % 16, i % 10))
v.append('endmodule')
open(out + '.v', 'w').write('\n'.join(v) + '\n')
# the test design names its outputs o[i]; rewrite the LPF accordingly
txt = open(lpf).read()
for i, p in enumerate(outs):
    txt = txt.replace('"%s"' % p, '"o[%d]"' % i)
open(out + '.lpf', 'w').write(txt)
print(len(outs) + 1, 'ports')
