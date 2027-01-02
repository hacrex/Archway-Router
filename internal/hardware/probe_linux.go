package hardware

import (
	"context"
	"encoding/csv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func memory(raw string) (total, available int64) {
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.Fields(line)
		if len(parts) != 3 || parts[2] != "kB" {
			continue
		}
		v := positive(parts[1])
		if v > 1<<50 {
			continue
		}
		v *= 1024
		switch parts[0] {
		case "MemTotal:":
			total = v
		case "MemAvailable:":
			available = v
		}
	}
	return
}
func platformProbe(ctx context.Context, h *Info) {
	h.Source = "linux_proc_sysfs"
	if b, e := os.ReadFile("/proc/meminfo"); e == nil {
		h.TotalRAM, h.AvailableRAM = memory(string(b))
	}
	paths, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device")
	for _, p := range paths {
		if ctx.Err() != nil {
			return
		}
		read := func(name string) string {
			b, _ := os.ReadFile(filepath.Join(p, name))
			return strings.TrimSpace(string(b))
		}
		if _, e := strconv.Atoi(strings.TrimPrefix(filepath.Base(filepath.Dir(p)), "card")); e != nil {
			continue
		}
		g := GPU{}
		switch read("vendor") {
		case "0x10de":
			g.Vendor = "NVIDIA"
		case "0x1002":
			g.Vendor = "AMD"
		case "0x8086":
			g.Vendor = "Intel"
		default:
			continue
		}
		g.DedicatedBytes = positive(read("mem_info_vram_total"))
		used, err := strconv.ParseInt(read("mem_info_vram_used"), 10, 64)
		if err == nil && used >= 0 && g.DedicatedBytes > 0 && used <= g.DedicatedBytes {
			g.AvailableBytes = g.DedicatedBytes - used
		}
		h.GPUs = append(h.GPUs, g)
	}
	// Read vendor telemetry when the system-installed utility is available.
	// Do not discover executables through PATH or invoke a shell.
	if _, err := os.Stat("/usr/bin/nvidia-smi"); err == nil {
		child, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if raw, err := exec.CommandContext(child, "/usr/bin/nvidia-smi", "--query-gpu=name,memory.total,memory.free", "--format=csv,noheader,nounits").Output(); err == nil && len(raw) < 1<<20 {
			if cards := nvidiaCards(string(raw)); len(cards) > 0 {
				filtered := []GPU{}
				for _, g := range h.GPUs {
					if g.Vendor != "NVIDIA" {
						filtered = append(filtered, g)
					}
				}
				h.GPUs = append(filtered, cards...)
			}
		}
	}
}
func nvidiaCards(raw string) []GPU {
	rows, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil {
		return nil
	}
	var cards []GPU
	for _, row := range rows {
		if len(row) != 3 {
			continue
		}
		total, e1 := strconv.ParseInt(strings.TrimSpace(row[1]), 10, 64)
		free, e2 := strconv.ParseInt(strings.TrimSpace(row[2]), 10, 64)
		if e1 != nil || e2 != nil || total <= 0 || total > 1<<30 || free < 0 || free > total {
			continue
		}
		cards = append(cards, GPU{Vendor: "NVIDIA", Name: strings.TrimSpace(row[0]), DedicatedBytes: total * 1048576, AvailableBytes: free * 1048576})
	}
	return cards
}
