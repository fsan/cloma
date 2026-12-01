package netmon

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type captureCall struct {
	sandbox string
	args    []string
}

// testPcap builds a one-packet Ethernet/IPv4/TCP capture.
func testPcap(t *testing.T) string {
	t.Helper()
	builder := newPcapBuilder(1, binary.LittleEndian)
	builder.add(1700000000, 0,
		ethernetFrame(0x0800,
			ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, tcpSegment(12345, 443, 0x02))))
	return builder.writeTo(t)
}

func newTestCaptureManager(t *testing.T, status string) (*CaptureManager, *[]captureCall, string) {
	t.Helper()
	fixture := testPcap(t)
	var mu sync.Mutex
	calls := &[]captureCall{}
	manager := &CaptureManager{
		Dir: t.TempDir(),
		Exec: func(ctx context.Context, sandboxName string, args ...string) (string, error) {
			mu.Lock()
			*calls = append(*calls, captureCall{sandbox: sandboxName, args: append([]string(nil), args...)})
			mu.Unlock()
			return "", nil
		},
		Download: func(ctx context.Context, sandboxName, id, dest string) error {
			data, err := os.ReadFile(fixture)
			if err != nil {
				return err
			}
			return os.WriteFile(dest, data, 0600)
		},
		ListSandboxes: func(ctx context.Context) ([]SandboxStatus, error) {
			return []SandboxStatus{{Name: "cloma-demo", Status: status}}, nil
		},
	}
	return manager, calls, fixture
}

func TestCaptureLifecycle(t *testing.T) {
	manager, calls, _ := newTestCaptureManager(t, "running")
	ctx := context.Background()

	capture, err := manager.Start(ctx, "cloma-demo", CaptureOptions{Filter: "tcp port 443"})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if capture.Status != CaptureRunning || capture.Sandbox != "cloma-demo" {
		t.Fatalf("capture = %+v", capture)
	}
	if capture.Interface != "any" || capture.Snaplen != defaultSnaplen {
		t.Errorf("defaults = iface %q snaplen %d", capture.Interface, capture.Snaplen)
	}
	if !strings.HasPrefix(capture.ID, "cap-") {
		t.Errorf("id = %q", capture.ID)
	}

	// Metadata is written atomically before the capture is reported running.
	raw, err := os.ReadFile(filepath.Join(manager.Dir, capture.ID+".json"))
	if err != nil {
		t.Fatalf("read metadata: %v", err)
	}
	var stored Capture
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("decode metadata: %v", err)
	}
	if stored.Status != CaptureRunning {
		t.Errorf("stored status = %q", stored.Status)
	}

	// Start script is invoked as sh -c <script> sh <id> <filter> <iface> <snaplen>.
	if len(*calls) != 1 {
		t.Fatalf("exec calls = %d, want 1", len(*calls))
	}
	start := (*calls)[0]
	if start.sandbox != "cloma-demo" {
		t.Errorf("start sandbox = %q", start.sandbox)
	}
	if len(start.args) != 8 || start.args[0] != "sh" || start.args[1] != "-c" || start.args[3] != "sh" {
		t.Fatalf("start args = %q", start.args)
	}
	if !strings.Contains(start.args[2], "tcpdump -i") || !strings.Contains(start.args[2], "setsid") {
		t.Errorf("start script = %q", start.args[2])
	}
	if start.args[4] != capture.ID || start.args[5] != "tcp port 443" || start.args[6] != "any" || start.args[7] != "262144" {
		t.Errorf("start positional args = %q", start.args[4:])
	}

	// While running, pcap and packets are refused.
	if _, err := manager.PcapPath(capture.ID); !errors.Is(err, ErrCaptureRunning) {
		t.Errorf("PcapPath while running = %v, want ErrCaptureRunning", err)
	}
	if _, err := manager.Packets(capture.ID, 10, ""); !errors.Is(err, ErrCaptureRunning) {
		t.Errorf("Packets while running = %v, want ErrCaptureRunning", err)
	}

	stopped, err := manager.Stop(ctx, capture.ID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.Status != CaptureCompleted || stopped.StoppedAt == nil {
		t.Fatalf("stopped = %+v", stopped)
	}
	if stopped.Packets != 1 || stopped.Size <= 0 {
		t.Errorf("stopped packets/size = %d/%d", stopped.Packets, stopped.Size)
	}
	if stopped.File == "" {
		t.Errorf("stopped file is empty")
	}
	if _, err := os.Stat(filepath.Join(manager.Dir, capture.ID+".pcap")); err != nil {
		t.Errorf("pcap not stored: %v", err)
	}

	// Stop script and cleanup were invoked.
	var sawStop, sawCleanup bool
	for _, call := range *calls {
		if len(call.args) >= 3 {
			if strings.Contains(call.args[2], "kill -INT") && strings.Contains(call.args[2], "capture produced no data") {
				sawStop = true
			}
			if strings.Contains(call.args[2], `rm -f "$dir/$id.pcap"`) {
				sawCleanup = true
			}
		}
	}
	if !sawStop {
		t.Errorf("stop script was not invoked: %+v", *calls)
	}
	if !sawCleanup {
		t.Errorf("cleanup script was not invoked: %+v", *calls)
	}

	packets, err := manager.Packets(capture.ID, 10, "")
	if err != nil {
		t.Fatalf("Packets: %v", err)
	}
	if packets.Total != 1 || len(packets.Packets) != 1 {
		t.Fatalf("packet list = %+v", packets)
	}
	if packets.Packets[0].Protocol != "TCP" || packets.Packets[0].DstPort != 443 {
		t.Errorf("packet = %+v", packets.Packets[0])
	}

	filtered, err := manager.Packets(capture.ID, 10, "tcp.port == 443")
	if err != nil {
		t.Fatalf("filtered Packets: %v", err)
	}
	if filtered.Matched != 1 || len(filtered.Packets) != 1 || filtered.Filter != "tcp.port == 443" {
		t.Errorf("filtered packets = %+v", filtered)
	}
	if _, err := manager.Packets(capture.ID, 10, "tcp.port =="); err == nil {
		t.Error("invalid display filter should fail")
	}

	detail, err := manager.Packet(capture.ID, 1)
	if err != nil {
		t.Fatalf("Packet detail: %v", err)
	}
	if detail.Packet.Protocol != "TCP" || detail.Hex == "" || len(detail.Layers) == 0 {
		t.Errorf("detail = %+v", detail)
	}
	if _, err := manager.Packet(capture.ID, 2); !errors.Is(err, ErrPacketNotFound) {
		t.Errorf("missing packet error = %v", err)
	}

	// Stopping again is idempotent.
	again, err := manager.Stop(ctx, capture.ID)
	if err != nil || again.Status != CaptureCompleted {
		t.Fatalf("second Stop = %+v, %v", again, err)
	}

	list, err := manager.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].ID != capture.ID {
		t.Errorf("list = %+v", list)
	}

	if err := manager.Delete(ctx, capture.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := manager.Get(capture.ID); !errors.Is(err, ErrCaptureNotFound) {
		t.Errorf("Get after delete = %v", err)
	}
	if _, err := os.Stat(filepath.Join(manager.Dir, capture.ID+".pcap")); !os.IsNotExist(err) {
		t.Errorf("pcap still exists: %v", err)
	}
}

func TestCaptureStartValidation(t *testing.T) {
	manager, calls, _ := newTestCaptureManager(t, "running")
	ctx := context.Background()

	cases := []struct {
		name string
		opts CaptureOptions
	}{
		{"control character in filter", CaptureOptions{Filter: "tcp\nport 443"}},
		{"bad interface", CaptureOptions{Interface: "eth 0"}},
		{"snaplen too large", CaptureOptions{Snaplen: 300000}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := manager.Start(ctx, "cloma-demo", tt.opts); err == nil {
				t.Fatalf("Start(%+v) succeeded, want error", tt.opts)
			}
		})
	}
	if len(*calls) != 0 {
		t.Errorf("exec was called for invalid options: %+v", *calls)
	}

	if _, err := manager.Start(ctx, "missing", CaptureOptions{}); err == nil {
		t.Fatal("Start on a missing sandbox should fail")
	}
}

func TestCaptureStartRequiresRunningSandbox(t *testing.T) {
	manager, calls, _ := newTestCaptureManager(t, "stopped")
	if _, err := manager.Start(context.Background(), "cloma-demo", CaptureOptions{}); err == nil {
		t.Fatal("Start on a stopped sandbox should fail")
	}
	if len(*calls) != 0 {
		t.Errorf("exec was called for a stopped sandbox: %+v", *calls)
	}
}

func TestCaptureStopFailurePreservesError(t *testing.T) {
	manager, calls, _ := newTestCaptureManager(t, "running")
	manager.Exec = func(ctx context.Context, sandboxName string, args ...string) (string, error) {
		*calls = append(*calls, captureCall{sandbox: sandboxName, args: append([]string(nil), args...)})
		if len(args) >= 3 && strings.Contains(args[2], "capture produced no data") {
			return "", errors.New("boom")
		}
		return "", nil
	}
	capture, err := manager.Start(context.Background(), "cloma-demo", CaptureOptions{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	stopped, err := manager.Stop(context.Background(), capture.ID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.Status != CaptureCompleted {
		t.Fatalf("status = %q, want completed (download succeeded)", stopped.Status)
	}
	if !strings.Contains(stopped.Error, "boom") {
		t.Errorf("error = %q, want stop warning", stopped.Error)
	}
}

func TestCaptureScriptsLifecycle(t *testing.T) {
	fixture := testPcap(t)
	binDir := t.TempDir()
	fakeTcpdump := `#!/bin/sh
out=
while [ $# -gt 0 ]; do
  case "$1" in
    -w) out="$2"; shift 2 ;;
    *) shift ;;
  esac
done
[ -n "$out" ] || exit 1
cp "$FAKE_CAPTURE_PCAP" "$out" || exit 1
trap 'exit 0' INT TERM
while :; do sleep 1; done
`
	if err := os.WriteFile(filepath.Join(binDir, "tcpdump"), []byte(fakeTcpdump), 0755); err != nil {
		t.Fatalf("write fake tcpdump: %v", err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_CAPTURE_PCAP", fixture)

	id, err := newCaptureID()
	if err != nil {
		t.Fatalf("newCaptureID: %v", err)
	}
	pcapPath := filepath.Join(captureSandboxDir, id+".pcap")
	pidPath := filepath.Join(captureSandboxDir, id+".pid")
	defer func() {
		_ = os.Remove(pcapPath)
		_ = os.Remove(pidPath)
		_ = os.Remove(filepath.Join(captureSandboxDir, id+".log"))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	runScript := func(script string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", script, "sh"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("script failed: %v: %s", err, out)
		}
		return string(out)
	}

	runScript(captureStartScript, id, "tcp port 443", "any", "262144")
	if _, err := os.Stat(pidPath); err != nil {
		t.Fatalf("pid file not written: %v", err)
	}
	if stat, err := os.Stat(pcapPath); err != nil || stat.Size() == 0 {
		t.Fatalf("capture file not created: %v", err)
	}

	runScript(captureStopScript, id)
	if _, err := os.Stat(pidPath); !os.IsNotExist(err) {
		t.Errorf("pid file still exists after stop: %v", err)
	}
	fixtureData, _ := os.ReadFile(fixture)
	got, err := os.ReadFile(pcapPath)
	if err != nil {
		t.Fatalf("read capture: %v", err)
	}
	if string(got) != string(fixtureData) {
		t.Errorf("capture content differs from the fake tcpdump output")
	}

	runScript(captureCleanupScript, id)
	if _, err := os.Stat(pcapPath); !os.IsNotExist(err) {
		t.Errorf("capture file still exists after cleanup: %v", err)
	}
}

func TestCaptureIDsAndValidation(t *testing.T) {
	first, err := newCaptureID()
	if err != nil {
		t.Fatalf("newCaptureID: %v", err)
	}
	second, err := newCaptureID()
	if err != nil {
		t.Fatalf("newCaptureID: %v", err)
	}
	if first == second {
		t.Fatalf("duplicate capture id %q", first)
	}
	if err := validateCaptureID(first); err != nil {
		t.Errorf("validateCaptureID(%q) = %v", first, err)
	}
	for _, invalid := range []string{"", "cap-", "../cap-1-abcdef12", "cap-1-ABCDEF12", "cap-1-abc"} {
		if err := validateCaptureID(invalid); err == nil {
			t.Errorf("validateCaptureID(%q) should fail", invalid)
		}
	}
	if err := validateCaptureFilter(strings.Repeat("a", 600)); err == nil {
		t.Error("long filter should fail")
	}
	if err := validateCaptureInterface(""); err == nil {
		t.Error("empty interface should fail")
	}
	if err := validateCaptureInterface("eth0"); err != nil {
		t.Errorf("eth0 interface: %v", err)
	}
}
