package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScanAndCleanNetworkCaptures(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	captureDir := filepath.Join(home, ".cloma", "net", "captures")
	if err := os.MkdirAll(captureDir, 0o700); err != nil {
		t.Fatalf("MkdirAll(captures): %v", err)
	}

	write := func(name string, data []byte) string {
		path := filepath.Join(captureDir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", name, err)
		}
		return path
	}

	const (
		completedID  = "cap-1700000000-aaaaaaaa"
		metadataID   = "cap-1700000001-bbbbbbbb"
		orphanID     = "cap-1700000002-cccccccc"
		oldTempID    = "cap-1700000003-dddddddd"
		recentTempID = "cap-1700000004-eeeeeeee"
		runningID    = "cap-1700000005-ffffffff"
	)

	completedJSON := write(completedID+".json", []byte(`{"id":"`+completedID+`","sandbox":"cloma-demo","status":"completed","packets":42}`))
	completedPcap := write(completedID+".pcap", []byte("pcap-completed"))
	metadataOnly := write(metadataID+".json", []byte(`{"id":"`+metadataID+`","sandbox":"cloma-demo","status":"error","error":"capture produced no data"}`))
	orphanPcap := write(orphanID+".pcap", []byte("pcap-orphan"))
	oldTemp := write(oldTempID+".1700000000000000000.tmp", []byte(`{"id":"`+oldTempID+`"}`))
	recentTemp := write(recentTempID+".1700000000000000001.tmp", []byte(`{"id":"`+recentTempID+`"}`))
	runningJSON := write(runningID+".json", []byte(`{"id":"`+runningID+`","sandbox":"cloma-demo","status":"running"}`))

	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(oldTemp, old, old); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	report := scanDangling(context.Background(), nil)
	captures := make(map[string]DanglingItem)
	for _, item := range report.Items {
		if item.Kind == DanglingCapture {
			captures[item.Name] = item
		}
	}

	want := []string{completedID, metadataID, orphanID, oldTempID}
	for _, id := range want {
		item, ok := captures[id]
		if !ok {
			t.Errorf("capture %s was not reported", id)
			continue
		}
		if !item.Verified {
			t.Errorf("capture %s verified = false", id)
		}
		if item.SizeBytes == 0 {
			t.Errorf("capture %s size = 0", id)
		}
	}
	if _, ok := captures[runningID]; ok {
		t.Error("running capture was reported as cleanable")
	}
	if _, ok := captures[recentTempID]; ok {
		t.Error("recent temp file was reported as cleanable")
	}

	completed := captures[completedID]
	if len(completed.Paths) != 2 {
		t.Errorf("completed capture paths = %v, want json+pcap", completed.Paths)
	}

	// The capture category must be cleanable and included in --all.
	cleanable := false
	for _, cat := range report.Categories {
		if cat.Kind == DanglingCapture {
			cleanable = cat.Cleanable
		}
	}
	if !cleanable {
		t.Error("capture category is not cleanable")
	}
	sawCapture := false
	for _, kind := range AllDanglingKinds() {
		if kind == DanglingCapture {
			sawCapture = true
		}
	}
	if !sawCapture {
		t.Error("AllDanglingKinds did not include capture")
	}

	result := cleanDanglingReport(report, []DanglingKind{DanglingCapture})
	if len(result.Errors) != 0 {
		t.Fatalf("cleanup errors: %+v", result.Errors)
	}
	if result.RemovedCount != len(want) {
		t.Errorf("removed %d captures, want %d", result.RemovedCount, len(want))
	}

	// Completed, metadata-only, orphan and old-temp files are gone.
	for _, path := range []string{completedJSON, completedPcap, metadataOnly, orphanPcap, oldTemp} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s still exists (err=%v)", path, err)
		}
	}
	// Active and recent in-progress files survive.
	for _, path := range []string{runningJSON, recentTemp} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s was removed: %v", path, err)
		}
	}
}

func TestParseDanglingKindsAcceptsCaptures(t *testing.T) {
	kinds, err := ParseDanglingKinds([]string{"captures"})
	if err != nil {
		t.Fatalf("ParseDanglingKinds(captures): %v", err)
	}
	if len(kinds) != 1 || kinds[0] != DanglingCapture {
		t.Fatalf("kinds = %v, want [%s]", kinds, DanglingCapture)
	}
}
