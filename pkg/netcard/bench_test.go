package netcard

import "testing"

// BenchmarkJudge measures one card call of the firmware's datapath: one header through the
// pipeline and the flow-log drain.
func BenchmarkJudge(b *testing.B) {
	c := New()
	defer c.Close()
	h := []Header{{Src: ip("10.244.1.6"), Dst: ip("10.244.1.5"), Sport: 1234, Dport: 80, Proto: ProtoTCP}}
	c0 := c.Cycles()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Run(h, 0)
		c.Flows()
	}
	b.ReportMetric(float64(c.Cycles()-c0)/float64(b.N), "clocks/op")
}
