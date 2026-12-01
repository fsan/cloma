package netmon

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCollectorSnapshotRunsScriptInSandbox(t *testing.T) {
	var gotName string
	var gotArgs []string

	collector := &Collector{
		Exec: func(ctx context.Context, sandboxName string, args ...string) (string, error) {
			gotName = sandboxName
			gotArgs = args
			return procSample, nil
		},
	}

	snapshot, err := collector.Snapshot(context.Background(), "cloma-demo")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if gotName != "cloma-demo" {
		t.Errorf("sandbox = %q, want cloma-demo", gotName)
	}
	if len(gotArgs) != 3 || gotArgs[0] != "/bin/sh" || gotArgs[1] != "-c" {
		t.Fatalf("exec args = %v, want /bin/sh -c <script>", gotArgs)
	}
	if !strings.Contains(gotArgs[2], "#SOURCE") || !strings.Contains(gotArgs[2], "/proc/net/") {
		t.Errorf("embedded script missing expected markers")
	}
	if snapshot.Source != "proc" || len(snapshot.Sockets) != 4 {
		t.Errorf("snapshot = source %q, %d sockets", snapshot.Source, len(snapshot.Sockets))
	}
}

func TestCollectorSnapshotError(t *testing.T) {
	want := errors.New("exec failed")
	collector := &Collector{
		Exec: func(ctx context.Context, sandboxName string, args ...string) (string, error) {
			return "", want
		},
	}
	_, err := collector.Snapshot(context.Background(), "cloma-demo")
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func TestParseSnapshotSSWithMetadata(t *testing.T) {
	data := "#SOURCE ss\n" + ssSample + "#ROUTE\nIface\tDestination\tGateway\neth0\t00000000\t0100A8C0\n#GATEWAY default via 192.168.64.1 dev eth0\n"
	snapshot, err := ParseSnapshot([]byte(data))
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	if snapshot.Source != "ss" {
		t.Errorf("source = %q, want ss", snapshot.Source)
	}
	if len(snapshot.Sockets) != 5 {
		t.Errorf("sockets = %d, want 5", len(snapshot.Sockets))
	}
	if snapshot.Gateway != "192.168.64.1" {
		t.Errorf("gateway = %q, want 192.168.64.1", snapshot.Gateway)
	}
}

func TestParseSnapshotSourceAfterBanner(t *testing.T) {
	data := "Starting sandboxd daemon...\n#SOURCE ss\n" + ssSample
	snapshot, err := ParseSnapshot([]byte(data))
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	if snapshot.Source != "ss" || len(snapshot.Sockets) != 5 {
		t.Errorf("snapshot = source %q, %d sockets", snapshot.Source, len(snapshot.Sockets))
	}
}

func TestParseSnapshotProcDetection(t *testing.T) {
	// No #SOURCE marker: content that looks like /proc/net must still parse.
	snapshot, err := ParseSnapshot([]byte(procSample))
	if err != nil {
		t.Fatalf("ParseSnapshot: %v", err)
	}
	if snapshot.Source != "proc" || len(snapshot.Sockets) != 4 {
		t.Errorf("snapshot = source %q, %d sockets", snapshot.Source, len(snapshot.Sockets))
	}
}
