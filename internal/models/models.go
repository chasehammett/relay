// Package models sets relay up to run on open-weight models on your own
// hardware or a rented GPU box: it looks at the machine, picks models that
// fit, and writes the serving files and the relay agents that use them.
//
//	vLLM    NVIDIA GPU + Docker. Continuous batching and automatic prefix
//	        caching, so parallel workers and factory stations share the GPU
//	        well. One server per model, each on its own GPU when there are
//	        several.
//	Ollama  anything else (Mac, CPU-only VPS, small GPU). Simpler, much less
//	        batching; relay caps requests to its parallel slots.
package models

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// GPU is one accelerator.
type GPU struct {
	Name   string `json:"name"`
	MemGiB int    `json:"mem_gib"`
}

// Hardware is what relay found on this machine.
type Hardware struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	CPUs   int    `json:"cpus"`
	RAMGiB int    `json:"ram_gib"`
	GPUs   []GPU  `json:"gpus,omitempty"`
	Docker bool   `json:"docker"`
	Ollama bool   `json:"ollama"`
	// AppleSilicon machines share RAM with the GPU; Ollama uses it.
	AppleSilicon bool `json:"apple_silicon"`
}

// VRAM is the memory of the largest GPU, in GiB.
func (h Hardware) VRAM() int {
	m := 0
	for _, g := range h.GPUs {
		m = max(m, g.MemGiB)
	}
	return m
}

// Runner runs a command and returns its output; tests replace it.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

func execRunner(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return string(out), err
}

// Detect inspects the machine. Missing tools are reported as absent, never
// as errors.
func Detect(ctx context.Context, run Runner) Hardware {
	if run == nil {
		run = execRunner
	}
	h := Hardware{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU()}
	h.AppleSilicon = h.OS == "darwin" && h.Arch == "arm64"
	h.RAMGiB = ramGiB(ctx, run, h.OS)
	if out, err := run(ctx, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"); err == nil {
		h.GPUs = parseNvidiaSMI(out)
	}
	if _, err := run(ctx, "docker", "info", "--format", "{{.ServerVersion}}"); err == nil {
		h.Docker = true
	}
	if _, err := run(ctx, "ollama", "--version"); err == nil {
		h.Ollama = true
	}
	return h
}

// parseNvidiaSMI reads "NVIDIA GeForce RTX 4090, 24564" lines (MiB).
func parseNvidiaSMI(out string) []GPU {
	var gpus []GPU
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		name, mem, ok := strings.Cut(sc.Text(), ",")
		if !ok {
			continue
		}
		mib, err := strconv.Atoi(strings.TrimSpace(mem))
		if err != nil {
			continue
		}
		gpus = append(gpus, GPU{Name: strings.TrimSpace(name), MemGiB: (mib + 512) / 1024})
	}
	return gpus
}

func ramGiB(ctx context.Context, run Runner, goos string) int {
	switch goos {
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0
		}
		return parseMeminfo(string(b))
	case "darwin":
		out, err := run(ctx, "sysctl", "-n", "hw.memsize")
		if err != nil {
			return 0
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
		return int(n >> 30)
	}
	return 0
}

func parseMeminfo(s string) int {
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "MemTotal:") {
			f := strings.Fields(l)
			if len(f) >= 2 {
				kb, _ := strconv.Atoi(f[1])
				return (kb + 512*1024) >> 20
			}
		}
	}
	return 0
}

// Describe is a one-paragraph summary of the hardware.
func (h Hardware) Describe() string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s/%s, %d CPUs, %d GiB RAM", h.OS, h.Arch, h.CPUs, h.RAMGiB)
	for i, g := range h.GPUs {
		fmt.Fprintf(&b, ", GPU %d: %s (%d GiB)", i, g.Name, g.MemGiB)
	}
	if len(h.GPUs) == 0 {
		b.WriteString(", no NVIDIA GPU")
	}
	if h.AppleSilicon {
		b.WriteString(", Apple silicon (unified memory)")
	}
	fmt.Fprintf(&b, "; docker=%v ollama=%v", h.Docker, h.Ollama)
	return b.String()
}
