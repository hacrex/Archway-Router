//go:build !linux && !darwin && !windows

package hardware

import "context"

func platformProbe(ctx context.Context, h *Info) {}
