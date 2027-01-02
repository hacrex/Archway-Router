package hardware

import "testing"

func TestMemory(t *testing.T) {
	total, free := memory("MemTotal: 1000 kB\nMemAvailable: 500 kB\nMemFree: 900 kB\n")
	if total != 1024000 || free != 512000 {
		t.Fatal(total, free)
	}
	total, free = memory("MemTotal: nonsense kB\nMemAvailable: -1 kB\n")
	if total != 0 || free != 0 {
		t.Fatal(total, free)
	}
}
func TestNVIDIA(t *testing.T) {
	cards := nvidiaCards("NVIDIA test, 8192, 4096\ninvalid, N/A, N/A\n")
	if len(cards) != 1 || cards[0].DedicatedBytes != 8*GiB || cards[0].AvailableBytes != 4*GiB {
		t.Fatal(cards)
	}
}
