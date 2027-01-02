package hardware

import (
	"context"
	"testing"
)

func TestEstimate(t *testing.T) {
	for _, x := range []struct {
		h             Info
		size          int64
		ram, gpu, rec string
	}{
		{Info{}, 4 * GiB, "unknown", "unknown", "measure_before_loading"},
		{Info{AvailableRAM: 8 * GiB}, 4 * GiB, "likely", "unknown", "candidate_cpu"},
		{Info{AvailableRAM: 2 * GiB}, 4 * GiB, "insufficient_estimate", "unknown", "consider_smaller_quantized_model"},
		{Info{AvailableRAM: 2 * GiB, GPUs: []GPU{{DedicatedBytes: 8 * GiB, AvailableBytes: 7 * GiB}}}, 4 * GiB, "insufficient_estimate", "likely", "candidate_gpu"},
		{Info{GPUs: []GPU{{DedicatedBytes: 8 * GiB, AvailableBytes: 3 * GiB}, {DedicatedBytes: 8 * GiB, AvailableBytes: 3 * GiB}}}, 4 * GiB, "unknown", "insufficient_estimate", "measure_before_loading"},
		{Info{GPUs: []GPU{{Shared: true, DedicatedBytes: 16 * GiB, AvailableBytes: 16 * GiB}}}, 4 * GiB, "unknown", "unknown", "measure_before_loading"},
		{Info{AvailableRAM: 8 * GiB}, -1, "unknown", "unknown", "measure_before_loading"},
	} {
		f := Estimate(x.h, x.size)
		if f.RAM != x.ram || f.GPU != x.gpu || f.Recommendation != x.rec {
			t.Errorf("%+v => %+v", x, f)
		}
	}
}
func TestProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := Probe(ctx)
	if h.OS == "" || h.Architecture == "" || h.LogicalCPUs < 1 || h.AvailableRAM > h.TotalRAM {
		t.Fatal(h)
	}
}
