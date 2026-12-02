package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SandboxUsage is a snapshot of resource usage inside one sandbox. Counters are
// read from inside the sandbox, so they describe that sandbox's VM rather than
// the host. Stopped sandboxes carry Running=false and no measurements.
type SandboxUsage struct {
	Name           string  `json:"name"`
	Running        bool    `json:"running"`
	CPUPercent     float64 `json:"cpu_percent"`
	CPUCores       int     `json:"cpu_cores,omitempty"`
	MemUsedBytes   uint64  `json:"mem_used_bytes"`
	MemTotalBytes  uint64  `json:"mem_total_bytes"`
	DiskUsedBytes  uint64  `json:"disk_used_bytes"`
	DiskTotalBytes uint64  `json:"disk_total_bytes"`
	Load1          float64 `json:"load1,omitempty"`
	Processes      int     `json:"processes,omitempty"`
	Error          string  `json:"error,omitempty"`
}

// usageScript is executed inside each running sandbox. It samples /proc/stat
// twice 350ms apart for an instantaneous CPU share, reads memory from
// /proc/meminfo, and disk usage from df. Every value is printed as key=value so
// parsing stays simple across shells. Missing data degrades to zero instead of
// failing the whole sample.
const usageScript = `
set -u

read_cpu() {
  awk '/^cpu /{print $2+$3+$4+$5+$6+$7+$8+$9, $5+$6; exit}' /proc/stat 2>/dev/null
}

set -- $(read_cpu)
t1=${1:-0}; i1=${2:-0}
sleep 0.35
set -- $(read_cpu)
t2=${1:-0}; i2=${2:-0}
dt=$((t2-t1)); di=$((i2-i1))
busy=$((dt-di))
[ "$busy" -lt 0 ] && busy=0
cpu_milli=0
if [ "$dt" -gt 0 ]; then cpu_milli=$((busy*10000/dt)); fi

mem_total_kb=0; mem_avail_kb=0
if [ -r /proc/meminfo ]; then
  mem_total_kb=$(awk '/^MemTotal:/{print $2; exit}' /proc/meminfo)
  mem_avail_kb=$(awk '/^MemAvailable:/{print $2; exit}' /proc/meminfo)
  [ -z "$mem_avail_kb" ] && mem_avail_kb=$(awk '/^MemFree:/{print $2; exit}' /proc/meminfo)
fi
[ -z "$mem_total_kb" ] && mem_total_kb=0
[ -z "$mem_avail_kb" ] && mem_avail_kb=0

disk_used=0; disk_total=0
if command -v df >/dev/null 2>&1; then
  df_out=$(df -P -B1 / 2>/dev/null | awk 'NR==2{print $3" "$2}')
  if [ -z "$df_out" ]; then
    df_out=$(df -P -k / 2>/dev/null | awk 'NR==2{print $3*1024" "$2*1024}')
  fi
  set -- $df_out
  [ -n "${1:-}" ] && disk_used=$1
  [ -n "${2:-}" ] && disk_total=$2
fi

load1=0; procs=0
if [ -r /proc/loadavg ]; then
  set -- $(cat /proc/loadavg)
  load1=${1:-0}
  procpair=${4:-0/0}
  procs=${procpair#*/}
fi

cores=$(getconf _NPROCESSORS_ONLN 2>/dev/null || nproc 2>/dev/null || echo 1)
[ -z "$cores" ] && cores=1

printf 'cpu_milli=%s\n' "$cpu_milli"
printf 'cores=%s\n' "$cores"
printf 'mem_total_kb=%s\n' "$mem_total_kb"
printf 'mem_avail_kb=%s\n' "$mem_avail_kb"
printf 'disk_used=%s\n' "$disk_used"
printf 'disk_total=%s\n' "$disk_total"
printf 'load1=%s\n' "$load1"
printf 'procs=%s\n' "$procs"
`

// UsageFor returns usage for the named sandboxes. When names is empty it
// samples every cloma-managed sandbox. Only running sandboxes are executed in
// (which would otherwise start a stopped sandbox); stopped or unknown names are
// returned with Running=false so callers can render a row for them.
func UsageFor(ctx context.Context, names []string) ([]SandboxUsage, error) {
	sandboxes, err := ListContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list sandboxes: %w", err)
	}

	type liveInfo struct {
		exists  bool
		running bool
	}
	live := make(map[string]liveInfo, len(sandboxes))
	for _, sb := range sandboxes {
		live[sb.Name] = liveInfo{exists: true, running: sb.running()}
	}

	// Deduplicate requested names while preserving the caller's order.
	var requested []string
	seen := make(map[string]bool)
	if len(names) == 0 {
		for _, sb := range sandboxes {
			if strings.HasPrefix(sb.Name, "cloma-") {
				requested = append(requested, sb.Name)
			}
		}
	} else {
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			requested = append(requested, name)
		}
	}

	results := make([]SandboxUsage, len(requested))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	for i, name := range requested {
		info := live[name]
		if !info.exists {
			results[i] = SandboxUsage{Name: name, Error: "sandbox not found"}
			continue
		}
		if !info.running {
			results[i] = SandboxUsage{Name: name}
			continue
		}

		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i] = sampleUsage(ctx, name)
		}(i, name)
	}
	wg.Wait()

	sort.SliceStable(results, func(i, j int) bool { return results[i].Name < results[j].Name })
	return results, nil
}

// sampleUsage runs the sampling script in one sandbox.
func sampleUsage(ctx context.Context, name string) SandboxUsage {
	// A sample normally takes well under a second; the timeout protects the UI
	// from a wedged sandbox or CLI.
	execCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	backend := DetectBackend()
	cmd := backend.CommandContext(execCtx, "exec", name, "sh", "-c", usageScript)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	usage := SandboxUsage{Name: name, Running: true}
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		usage.Error = strings.TrimSpace(msg)
		if len(usage.Error) > 240 {
			usage.Error = usage.Error[:240] + "…"
		}
		return usage
	}
	if execCtx.Err() != nil {
		usage.Error = "timed out reading usage"
		return usage
	}
	applyUsageOutput(&usage, stdout.String())
	return usage
}

// applyUsageOutput parses the key=value lines emitted by usageScript.
func applyUsageOutput(usage *SandboxUsage, output string) {
	values := make(map[string]string)
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, "=") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		values[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}

	if v, err := strconv.ParseFloat(values["cpu_milli"], 64); err == nil {
		usage.CPUPercent = v / 100
	}
	if v, err := strconv.Atoi(values["cores"]); err == nil && v > 0 {
		usage.CPUCores = v
	}
	memTotalKB := parseUint(values["mem_total_kb"])
	memAvailKB := parseUint(values["mem_avail_kb"])
	if memTotalKB >= memAvailKB {
		usage.MemTotalBytes = memTotalKB * 1024
		usage.MemUsedBytes = (memTotalKB - memAvailKB) * 1024
	}
	usage.DiskUsedBytes = parseUint(values["disk_used"])
	usage.DiskTotalBytes = parseUint(values["disk_total"])
	if v, err := strconv.ParseFloat(values["load1"], 64); err == nil {
		usage.Load1 = v
	}
	if v, err := strconv.Atoi(values["procs"]); err == nil {
		usage.Processes = v
	}
}

func parseUint(s string) uint64 {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	return v
}
