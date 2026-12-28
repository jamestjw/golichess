package main

import (
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strings"
)

var loggedCPUFeatures = []string{
	"sse4_1", "popcnt", "avx", "avx2", "bmi2", "avx_vnni", "avx512f", "avx512bw", "avx512_vnni",
	"asimd", "atomics", "asimdhp", "asimddp", "i8mm", "bf16", "sve", "sve2",
}

func logCPU() {
	attrs := []any{"arch", runtime.GOARCH, "cpus", runtime.NumCPU(), "go_max_procs", runtime.GOMAXPROCS(0)}
	if info, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		models, features := parseCPUInfo(string(info))
		attrs = append(attrs, "model", strings.Join(models, ", "), "features", strings.Join(features, " "))
	} else {
		attrs = append(attrs, "err", err)
	}
	slog.Info("cpu", attrs...)
}

func parseCPUInfo(info string) (models, features []string) {
	var implementer string
	addModel := func(model string) {
		if !slices.Contains(models, model) {
			models = append(models, model)
		}
	}
	found := map[string]bool{}
	for line := range strings.Lines(info) {
		key, value, _ := strings.Cut(line, ":")
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "model name":
			addModel(value)
		case "CPU implementer":
			implementer = value
		case "CPU part":
			addModel("implementer " + implementer + " part " + value)
		case "flags", "Features":
			for _, name := range strings.Fields(value) {
				found[name] = true
			}
		}
	}
	for _, name := range loggedCPUFeatures {
		if found[name] {
			features = append(features, name)
		}
	}
	return models, features
}
