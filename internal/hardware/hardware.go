// Package hardware reports best-effort host capacity, never a guarantee of model execution.
package hardware

import (
	"context"
	"runtime"
	"strconv"
	"strings"
)

const GiB int64 = 1 << 30

type GPU struct {
	Vendor         string `json:"vendor"`
	Name           string `json:"name,omitempty"`
	DedicatedBytes int64  `json:"dedicated_bytes,omitempty"`
	AvailableBytes int64  `json:"available_bytes,omitempty"`
	Shared         bool   `json:"shared,omitempty"`
}
type Info struct {
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
	LogicalCPUs  int    `json:"logical_cpus"`
	TotalRAM     int64  `json:"total_ram_bytes,omitempty"`
	AvailableRAM int64  `json:"available_ram_bytes,omitempty"`
	GPUs         []GPU  `json:"gpus"`
	Source       string `json:"source"`
}

func Probe(ctx context.Context) Info {
	h := Info{OS: runtime.GOOS, Architecture: runtime.GOARCH, LogicalCPUs: runtime.NumCPU(), GPUs: []GPU{}, Source: "best_effort"}
	platformProbe(ctx, &h)
	if h.TotalRAM <= 0 || h.AvailableRAM > h.TotalRAM {
		h.AvailableRAM = 0
	}
	return h
}
func positive(s string) int64 {
	n, e := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if e != nil || n < 0 {
		return 0
	}
	return n
}

type Fit struct {
	ModelBytes     int64  `json:"model_bytes"`
	EstimatedBytes int64  `json:"estimated_bytes,omitempty"`
	RAM            string `json:"ram"`
	GPU            string `json:"gpu"`
	Recommendation string `json:"recommendation"`
}

// Estimate uses stored model size as a weights proxy, 25% headroom plus 1 GiB.
// Context, KV cache, driver reservations and concurrent models can change real use.
func Estimate(h Info, size int64) Fit {
	f := Fit{ModelBytes: size, RAM: "unknown", GPU: "unknown", Recommendation: "measure_before_loading"}
	if size <= 0 || size > 1<<60 {
		return f
	}
	f.EstimatedBytes = size + size/4 + GiB
	if h.AvailableRAM > 0 {
		if h.AvailableRAM >= f.EstimatedBytes {
			f.RAM = "likely"
		} else {
			f.RAM = "insufficient_estimate"
		}
	}
	known := false
	for _, g := range h.GPUs {
		if g.Shared || g.AvailableBytes <= 0 || g.DedicatedBytes < g.AvailableBytes {
			continue
		}
		known = true
		if g.AvailableBytes >= f.EstimatedBytes {
			f.GPU = "likely"
			break
		}
	}
	if known && f.GPU != "likely" {
		f.GPU = "insufficient_estimate"
	}
	if f.GPU == "likely" {
		f.Recommendation = "candidate_gpu"
	} else if f.RAM == "likely" {
		f.Recommendation = "candidate_cpu"
	} else if f.RAM == "insufficient_estimate" {
		f.Recommendation = "consider_smaller_quantized_model"
	}
	return f
}
