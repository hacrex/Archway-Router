package hardware

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"time"
)

func platformProbe(ctx context.Context, h *Info) {
	h.Source = "macos_sysctl_system_profiler"
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if b, e := exec.CommandContext(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize").Output(); e == nil {
		h.TotalRAM = positive(string(b))
	}
	var out struct {
		Displays []struct {
			Name   string `json:"sppci_model"`
			Vendor string `json:"spdisplays_vendor"`
		} `json:"SPDisplaysDataType"`
	}
	if b, e := exec.CommandContext(ctx, "/usr/sbin/system_profiler", "SPDisplaysDataType", "-json").Output(); e == nil && len(b) < 1<<20 && json.Unmarshal(b, &out) == nil {
		for _, d := range out.Displays {
			v := strings.ToLower(d.Name + " " + d.Vendor)
			g := GPU{Name: d.Name}
			switch {
			case strings.Contains(v, "apple"):
				g.Vendor = "Apple"
				g.Shared = true
			case strings.Contains(v, "amd") || strings.Contains(v, "radeon"):
				g.Vendor = "AMD"
			case strings.Contains(v, "intel"):
				g.Vendor = "Intel"
			case strings.Contains(v, "nvidia"):
				g.Vendor = "NVIDIA"
			default:
				continue
			}
			h.GPUs = append(h.GPUs, g)
		}
	}
}
