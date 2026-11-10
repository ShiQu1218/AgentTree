// Package metrics reads this machine's CPU, memory and GPU load.
package metrics

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"

	"github.com/ShiQu1218/AgentTree/internal/proc"
)

const (
	gpuTimeout = 800 * time.Millisecond
	mebibyte   = 1 << 20
)

type GPU struct {
	Name           string   `json:"name"`
	UsagePercent   *float64 `json:"usagePercent"`
	VRAMUsedBytes  *int64   `json:"vramUsedBytes"`
	VRAMTotalBytes *int64   `json:"vramTotalBytes"`
}

type Snapshot struct {
	CollectedAt      time.Time `json:"collectedAt"`
	CPUPercent       *float64  `json:"cpuPercent"`
	MemoryUsedBytes  *uint64   `json:"memoryUsedBytes"`
	MemoryTotalBytes *uint64   `json:"memoryTotalBytes"`
	GPU              *GPU      `json:"gpu"`
}

// Collect reads what it can. A part that fails is left nil.
func Collect(ctx context.Context) Snapshot {
	s := Snapshot{CollectedAt: time.Now()}
	// Interval 0 reports usage since the previous call, so it never blocks.
	if v, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(v) == 1 && !math.IsNaN(v[0]) {
		pct := math.Min(math.Max(v[0], 0), 100)
		s.CPUPercent = &pct
	}
	if vm, err := mem.VirtualMemoryWithContext(ctx); err == nil && vm.Total > 0 {
		s.MemoryUsedBytes, s.MemoryTotalBytes = &vm.Used, &vm.Total
	}
	s.GPU = collectGPU(ctx)
	return s
}

func collectGPU(ctx context.Context) *GPU {
	ctx, cancel := context.WithTimeout(ctx, gpuTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=name,utilization.gpu,memory.used,memory.total", "--format=csv,noheader,nounits")
	proc.HideWindow(cmd)
	raw, err := cmd.Output()
	if err != nil {
		return nil // no NVIDIA GPU, or the tool is missing or slow
	}
	gpu, err := ParseNvidiaSmiCSV(string(raw))
	if err != nil {
		return nil
	}
	return gpu
}

// ParseNvidiaSmiCSV reads "name, utilization, memory used MiB, memory total MiB".
func ParseNvidiaSmiCSV(raw string) (*GPU, error) {
	rows, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil || len(rows) == 0 {
		return nil, errors.New("invalid NVIDIA metrics CSV")
	}
	// shortcut: only the first GPU is shown, extend the snapshot before supporting several.
	row := rows[0]
	if len(row) != 4 || strings.TrimSpace(row[0]) == "" {
		return nil, errors.New("invalid NVIDIA metrics columns")
	}
	values := make([]*float64, 3)
	for i, field := range row[1:] {
		field = strings.TrimSpace(field)
		if field == "[N/A]" || field == "N/A" || field == "[Not Supported]" {
			continue
		}
		v, err := strconv.ParseFloat(field, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return nil, fmt.Errorf("invalid NVIDIA field %d", i+1)
		}
		values[i] = &v
	}
	if values[0] != nil && *values[0] > 100 {
		return nil, errors.New("invalid GPU utilization")
	}
	used, err := mebibytes(values[1])
	if err != nil {
		return nil, err
	}
	total, err := mebibytes(values[2])
	if err != nil {
		return nil, err
	}
	if used != nil && total != nil && *used > *total {
		return nil, errors.New("VRAM usage exceeds total")
	}
	return &GPU{Name: strings.TrimSpace(row[0]), UsagePercent: values[0], VRAMUsedBytes: used, VRAMTotalBytes: total}, nil
}

func mebibytes(v *float64) (*int64, error) {
	if v == nil {
		return nil, nil
	}
	if *v >= float64(math.MaxInt64)/mebibyte {
		return nil, errors.New("VRAM out of range")
	}
	b := int64(*v * mebibyte)
	return &b, nil
}
