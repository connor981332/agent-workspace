package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Machine describes the computer a report was measured on, so that a slow runner can be told from a
// slow binary.
type Machine struct {
	CPU       string `json:"cpu"`
	Cores     int    `json:"cores"`
	LoadStart string `json:"load_start"` // 1, 5 and 15 minute averages, before the first operation
	LoadEnd   string `json:"load_end"`   // and after the last
}

const unknown = "unknown"

func machine() Machine {
	return Machine{CPU: cpuModel(), Cores: runtime.NumCPU(), LoadStart: loadAverage(), LoadEnd: unknown}
}

func cpuModel() string {
	if runtime.GOOS == "darwin" {
		return orUnknown(output("sysctl", "-n", "machdep.cpu.brand_string"))
	}
	data, _ := os.ReadFile("/proc/cpuinfo")
	if m := field(string(data), "model name"); m != "" {
		return m
	}
	// /proc/cpuinfo names no model on arm64; lscpu looks it up.
	return orUnknown(field(output("lscpu"), "Model name"))
}

func loadAverage() string {
	if runtime.GOOS == "darwin" {
		return orUnknown(strings.Trim(output("sysctl", "-n", "vm.loadavg"), "{ }"))
	}
	data, _ := os.ReadFile("/proc/loadavg")
	f := strings.Fields(string(data))
	return orUnknown(strings.Join(f[:min(3, len(f))], " "))
}

// field returns the value of the first "key : value" line.
func field(text, key string) string {
	for line := range strings.Lines(text) {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func output(name string, args ...string) string {
	out, _ := exec.Command(name, args...).Output()
	return strings.TrimSpace(string(out))
}

func orUnknown(s string) string {
	if s == "" {
		return unknown
	}
	return s
}
