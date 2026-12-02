package sandbox

import "testing"

func TestApplyUsageOutput(t *testing.T) {
	usage := SandboxUsage{Name: "cloma-demo", Running: true}
	output := `cpu_milli=1234
cores=8
mem_total_kb=8388608
mem_avail_kb=6291456
disk_used=10000000000
disk_total=64000000000
load1=0.42
procs=123
`
	applyUsageOutput(&usage, output)

	if usage.CPUPercent != 12.34 {
		t.Errorf("CPUPercent = %v, want 12.34", usage.CPUPercent)
	}
	if usage.CPUCores != 8 {
		t.Errorf("CPUCores = %d, want 8", usage.CPUCores)
	}
	const gib = uint64(1024 * 1024 * 1024)
	if usage.MemTotalBytes != 8*gib {
		t.Errorf("MemTotalBytes = %d, want %d", usage.MemTotalBytes, 8*gib)
	}
	if usage.MemUsedBytes != 2*gib {
		t.Errorf("MemUsedBytes = %d, want %d", usage.MemUsedBytes, 2*gib)
	}
	if usage.DiskUsedBytes != 10000000000 {
		t.Errorf("DiskUsedBytes = %d, want 10000000000", usage.DiskUsedBytes)
	}
	if usage.DiskTotalBytes != 64000000000 {
		t.Errorf("DiskTotalBytes = %d, want 64000000000", usage.DiskTotalBytes)
	}
	if usage.Load1 != 0.42 {
		t.Errorf("Load1 = %v, want 0.42", usage.Load1)
	}
	if usage.Processes != 123 {
		t.Errorf("Processes = %d, want 123", usage.Processes)
	}
}

func TestApplyUsageOutputIgnoresMalformedLines(t *testing.T) {
	usage := SandboxUsage{Name: "cloma-demo", Running: true}
	applyUsageOutput(&usage, "garbage\n\ncpu_milli=notanumber\nmem_total_kb=100\nmem_avail_kb=200\n")
	if usage.CPUPercent != 0 {
		t.Errorf("CPUPercent = %v, want 0 for malformed input", usage.CPUPercent)
	}
	// avail > total is inconsistent; both fields stay zero rather than
	// underflowing a uint64.
	if usage.MemUsedBytes != 0 || usage.MemTotalBytes != 0 {
		t.Errorf("mem = %d/%d, want 0/0", usage.MemUsedBytes, usage.MemTotalBytes)
	}
}
