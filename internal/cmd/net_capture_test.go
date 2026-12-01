package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fsan/cloma/internal/netmon"
)

func TestFormatCaptureDuration(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	stop := start.Add(2*time.Minute + 3*time.Second)
	capture := netmon.Capture{StartedAt: start, StoppedAt: &stop}
	if got := formatCaptureDuration(capture); got != "2m03s" {
		t.Errorf("duration = %q, want 2m03s", got)
	}

	shortStop := start.Add(1500 * time.Millisecond)
	capture = netmon.Capture{StartedAt: start, StoppedAt: &shortStop}
	if got := formatCaptureDuration(capture); got != "2s" && got != "1.5s" {
		t.Errorf("short duration = %q", got)
	}
}

func TestPacketEndpoint(t *testing.T) {
	tests := []struct {
		host string
		port int
		want string
	}{
		{"10.0.0.1", 443, "10.0.0.1:443"},
		{"::1", 3080, "[::1]:3080"},
		{"", 0, "*"},
		{"1.2.3.4", 0, "1.2.3.4"},
	}
	for _, tt := range tests {
		if got := packetEndpoint(tt.host, tt.port); got != tt.want {
			t.Errorf("packetEndpoint(%q,%d) = %q, want %q", tt.host, tt.port, got, tt.want)
		}
	}
}

func TestNetmonDedupe(t *testing.T) {
	got := netmonDedupe([]string{" a ", "b", "a", "", " b "})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("dedupe = %v, want [a b]", got)
	}
}

func TestRunCaptureDownload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLOMA_NET_CAPTURE_DIR", dir)

	id := "cap-1700000000-aabbccdd"
	pcap := []byte{0xd4, 0xc3, 0xb2, 0xa1, 2, 0, 4, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x00, 0x04, 0x00, 0x00, 1, 0, 0, 0}
	if err := os.WriteFile(filepath.Join(dir, id+".pcap"), pcap, 0600); err != nil {
		t.Fatalf("write pcap: %v", err)
	}
	meta := `{"id":"` + id + `","sandbox":"cloma-demo","status":"completed","started_at":"2026-12-01T10:00:00Z","packets":0,"size":24}`
	if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(meta), 0600); err != nil {
		t.Fatalf("write metadata: %v", err)
	}

	output := filepath.Join(t.TempDir(), "out.pcap")
	oldOutput, oldForce, oldJSON := captureOutput, captureForce, jsonOutput
	captureOutput, captureForce, jsonOutput = output, false, true
	defer func() { captureOutput, captureForce, jsonOutput = oldOutput, oldForce, oldJSON }()

	if err := runCaptureDownload(nil, []string{id}); err != nil {
		t.Fatalf("runCaptureDownload: %v", err)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if string(got) != string(pcap) {
		t.Errorf("output does not match pcap")
	}
}
