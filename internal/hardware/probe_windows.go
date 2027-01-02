package hardware

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func platformProbe(ctx context.Context, h *Info) {
	h.Source = "windows_cim"
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	script := `$ErrorActionPreference='Stop'; $o=Get-CimInstance Win32_OperatingSystem; $g=@(Get-CimInstance Win32_VideoController | ForEach-Object {$_.Name}); @{total=[long]$o.TotalVisibleMemorySize;available=[long]$o.FreePhysicalMemory;gpus=$g} | ConvertTo-Json -Compress`
	b, e := exec.CommandContext(ctx, filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", script).Output()
	var out struct {
		Total     int64    `json:"total"`
		Available int64    `json:"available"`
		GPUs      []string `json:"gpus"`
	}
	if e != nil || len(b) > 1<<20 || json.Unmarshal(b, &out) != nil {
		return
	}
	if out.Total > 0 && out.Total < 1<<50 {
		h.TotalRAM = out.Total * 1024
	}
	if out.Available > 0 && out.Available < 1<<50 {
		h.AvailableRAM = out.Available * 1024
	}
	for _, name := range out.GPUs {
		v := strings.ToLower(name)
		g := GPU{Name: name}
		switch {
		case strings.Contains(v, "nvidia"):
			g.Vendor = "NVIDIA"
		case strings.Contains(v, "amd") || strings.Contains(v, "radeon"):
			g.Vendor = "AMD"
		case strings.Contains(v, "intel"):
			g.Vendor = "Intel"
		default:
			continue
		}
		h.GPUs = append(h.GPUs, g)
	}
}
