// Go overlay only. Count direct codec calls, excluding title-internal
// calls. Sample endpoint and reply allocation once outside the timed loop.
package exec

import (
	"bytes"
	"runtime"
	"testing"
)

var encP2, decP2 int
var sampling bool
var sampled [2][2]uint64

// In the untimed sample compare the actual frozen bytes with the head
// and all earlier saves. A counter alone cannot distinguish intermediate
// states from redundant saves of the very same snapshot.
var distinct [][]byte

func recordP3(head, state []byte) {
	if bytes.Equal(head, state) {
		return
	}
	for _, b := range distinct {
		if bytes.Equal(b, state) {
			return
		}
	}
	distinct = append(distinct, state)
}

func sampleP2(i int) func() {
	if !sampling {
		return func() {}
	}
	var a runtime.MemStats
	runtime.ReadMemStats(&a)
	return func() {
		var b runtime.MemStats
		runtime.ReadMemStats(&b)
		sampled[i][0] += b.Mallocs - a.Mallocs
		sampled[i][1] += b.TotalAlloc - a.TotalAlloc
	}
}
func P2Benchmark(b *testing.B, op func()) {
	b.StopTimer()
	op()
	sampled = [2][2]uint64{}
	distinct = nil
	sampling = true
	op()
	sampling = false
	values := len(distinct)
	distinct = nil
	decP2, encP2 = 0, 0
	b.ReportAllocs()
	b.ResetTimer()
	b.StartTimer()
	for range b.N {
		op()
	}
	b.StopTimer()
	b.ReportMetric(float64(decP2)/float64(b.N), "D")
	b.ReportMetric(float64(encP2)/float64(b.N), "E")
	b.ReportMetric(float64(values), "distinct")
	for i, k := range []string{"endpoint", "reply"} {
		b.ReportMetric(float64(sampled[i][0]), k+"-alloc")
		b.ReportMetric(float64(sampled[i][1]), k+"-B")
	}
}
