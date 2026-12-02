package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fsan/cloma/internal/workspace"
)

// TestScanDanglingClassifiesLeftovers builds a fake cloma state directory and
// verifies that only data for sandboxes missing from the live list is flagged.
func TestScanDanglingClassifiesLeftovers(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	stateDir := filepath.Join(home, ".cloma")
	wsDir := filepath.Join(stateDir, "workspaces")
	tmpfsDir := workspace.TmpfsBaseDir()
	vmDir := dockerVMDir()

	for _, dir := range []string{
		filepath.Join(stateDir, sandboxRegistryDir),
		wsDir,
		tmpfsDir,
		vmDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}

	liveWorkspace := filepath.Join(wsDir, "cloma-live-workspace")
	deadWorkspace := filepath.Join(wsDir, "cloma-dead-workspace")
	orphanWorkspace := filepath.Join(wsDir, "cloma-orphan-workspace")
	tmpWorkspace := filepath.Join(tmpfsDir, "cloma-tmp")
	orphanTmpfs := filepath.Join(tmpfsDir, "cloma-orphan-tmpfs")
	for _, dir := range []string{liveWorkspace, deadWorkspace, orphanWorkspace, tmpWorkspace, orphanTmpfs} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "data.bin"), []byte("hello"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	// Live sandbox and stale registry entries.
	if err := StoreMetadata("cloma-live", liveWorkspace, "claude"); err != nil {
		t.Fatalf("StoreMetadata(live): %v", err)
	}
	if err := StoreWorkspace("cloma-dead", deadWorkspace); err != nil {
		t.Fatalf("StoreMetadata(dead): %v", err)
	}
	if err := StoreWorkspace("cloma-tmp", tmpWorkspace); err != nil {
		t.Fatalf("StoreMetadata(tmp): %v", err)
	}
	// A non-cloma entry must be ignored.
	if err := os.WriteFile(filepath.Join(stateDir, sandboxRegistryDir, "someone-else"), []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile(non-cloma registry): %v", err)
	}

	// VM state for a live sandbox, a dead sandbox with a cloma registry entry,
	// and a cloma-prefixed directory with no ownership proof.
	for _, name := range []string{"cloma-live", "cloma-dead", "cloma-vmdead"} {
		dir := filepath.Join(vmDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "disk.img"), []byte("vm"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	report := scanDangling(context.Background(), []string{"cloma-live"})

	got := make(map[DanglingKind]map[string]bool)
	for _, item := range report.Items {
		if got[item.Kind] == nil {
			got[item.Kind] = make(map[string]bool)
		}
		got[item.Kind][item.Name] = true
		if item.Kind == DanglingVMUnverified && item.Verified {
			t.Errorf("unverified VM %q was marked verified", item.Name)
		}
		if item.Kind == DanglingVM && !item.Verified {
			t.Errorf("verified VM %q was not marked verified", item.Name)
		}
		if item.Kind == DanglingVMUnverified && item.Evidence != "" {
			t.Errorf("unverified VM %q has evidence %q", item.Name, item.Evidence)
		}
	}

	want := map[DanglingKind][]string{
		DanglingRegistry:     {"cloma-dead", "cloma-tmp"},
		DanglingWorkspace:    {"cloma-dead-workspace", "cloma-orphan-workspace"},
		DanglingTmpfs:        {"cloma-tmp", "cloma-orphan-tmpfs"},
		DanglingVM:           {"cloma-dead"},
		DanglingVMUnverified: {"cloma-vmdead"},
	}
	for kind, names := range want {
		if len(got[kind]) != len(names) {
			t.Errorf("%s: got %v, want %v", kind, got[kind], names)
			continue
		}
		for _, name := range names {
			if !got[kind][name] {
				t.Errorf("%s: missing %q (got %v)", kind, name, got[kind])
			}
		}
	}

	// Live data must never be reported.
	if got[DanglingRegistry]["cloma-live"] {
		t.Error("live sandbox registry entry was reported as dangling")
	}
	if got[DanglingWorkspace]["cloma-live-workspace"] {
		t.Error("live workspace was reported as dangling")
	}
	if got[DanglingVM]["cloma-live"] || got[DanglingVMUnverified]["cloma-live"] {
		t.Error("live VM state was reported as dangling")
	}

	if report.TotalSizeBytes == 0 {
		t.Error("expected nonzero total size")
	}
	if report.ReclaimableBytes == 0 {
		t.Error("expected nonzero reclaimable size")
	}
	if report.UnverifiedBytes == 0 {
		t.Error("expected nonzero unverified size")
	}
	if report.ReclaimableBytes+report.UnverifiedBytes != report.TotalSizeBytes {
		t.Errorf("reclaimable %d + unverified %d != total %d",
			report.ReclaimableBytes, report.UnverifiedBytes, report.TotalSizeBytes)
	}
	if len(report.Categories) != len(danglingKindOrder) {
		t.Errorf("got %d categories, want %d", len(report.Categories), len(danglingKindOrder))
	}
	for _, cat := range report.Categories {
		if cat.Kind == DanglingVMUnverified && cat.Cleanable {
			t.Error("unverified VM category must not be cleanable")
		}
		if cat.Kind == DanglingVM && !cat.Cleanable {
			t.Error("verified VM category must be cleanable")
		}
	}
}

// TestCleanDanglingRemovesOnlySelected verifies cleanup removes the selected
// leftovers and preserves every path belonging to a live sandbox.
func TestCleanDanglingRemovesOnlySelected(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	stateDir := filepath.Join(home, ".cloma")
	wsDir := filepath.Join(stateDir, "workspaces")
	tmpfsDir := workspace.TmpfsBaseDir()
	vmDir := dockerVMDir()
	for _, dir := range []string{filepath.Join(stateDir, sandboxRegistryDir), wsDir, tmpfsDir, vmDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}

	liveWorkspace := filepath.Join(wsDir, "cloma-live-workspace")
	deadWorkspace := filepath.Join(wsDir, "cloma-dead-workspace")
	tmpWorkspace := filepath.Join(tmpfsDir, "cloma-tmp")
	for _, dir := range []string{liveWorkspace, deadWorkspace, tmpWorkspace} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}
	if err := StoreMetadata("cloma-live", liveWorkspace, "claude"); err != nil {
		t.Fatalf("StoreMetadata(live): %v", err)
	}
	if err := StoreWorkspace("cloma-dead", deadWorkspace); err != nil {
		t.Fatalf("StoreMetadata(dead): %v", err)
	}
	if err := StoreWorkspace("cloma-tmp", tmpWorkspace); err != nil {
		t.Fatalf("StoreMetadata(tmp): %v", err)
	}
	vmDead := filepath.Join(vmDir, "cloma-dead")
	vmUnverified := filepath.Join(vmDir, "cloma-vmdead")
	vmLive := filepath.Join(vmDir, "cloma-live")
	for _, dir := range []string{vmDead, vmUnverified, vmLive} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}

	report := scanDangling(context.Background(), []string{"cloma-live"})
	result := cleanDanglingReport(report, []DanglingKind{
		DanglingRegistry,
		DanglingWorkspace,
		DanglingTmpfs,
		DanglingVM,
	})
	if len(result.Errors) != 0 {
		t.Fatalf("cleanup errors: %+v", result.Errors)
	}
	if result.RemovedCount != len(report.Items)-1 {
		t.Errorf("removed %d items, want %d (unverified VM kept)", result.RemovedCount, len(report.Items)-1)
	}
	for _, item := range result.Removed {
		if item.Kind == DanglingVMUnverified {
			t.Errorf("unverified VM %q was removed", item.Name)
		}
	}

	// Dead data is gone.
	for _, path := range []string{
		filepath.Join(stateDir, sandboxRegistryDir, "cloma-dead"),
		filepath.Join(stateDir, sandboxRegistryDir, "cloma-tmp"),
		deadWorkspace,
		tmpWorkspace,
		vmDead,
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s still exists (err=%v)", path, err)
		}
	}

	// Live data survives.
	for _, path := range []string{
		filepath.Join(stateDir, sandboxRegistryDir, "cloma-live"),
		liveWorkspace,
		vmLive,
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("live path %s was removed: %v", path, err)
		}
	}

	// Unverified VM state has no cloma ownership proof, so it must survive even
	// when every cleanable category is selected.
	if _, err := os.Stat(vmUnverified); err != nil {
		t.Errorf("unverified VM path %s was removed: %v", vmUnverified, err)
	}
}

// TestRemoveDanglingItemRejectsForeignPaths verifies the cleanup guard refuses
// to touch anything outside cloma's own directories.
func TestRemoveDanglingItemRejectsForeignPaths(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	foreign := filepath.Join(home, "important", "cloma-evil")
	if err := os.MkdirAll(foreign, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	item := DanglingItem{Kind: DanglingWorkspace, Name: "cloma-evil", Path: foreign}
	err := removeDanglingItem(item, filepath.Join(home, ".cloma", "sandboxes"), filepath.Join(home, ".cloma", "workspaces"), filepath.Join(home, ".docker", "sandboxes", "vm"))
	if err == nil {
		t.Fatal("expected cleanup guard to reject a path outside the workspaces directory")
	}
	if _, statErr := os.Stat(foreign); statErr != nil {
		t.Errorf("foreign path was removed: %v", statErr)
	}
}

func TestApplyDanglingOptionsFiltersByAge(t *testing.T) {
	now := time.Now()
	report := &DanglingReport{
		Items: []DanglingItem{
			{Kind: DanglingWorkspace, Name: "old", SizeBytes: 100, Verified: true, Modified: now.Add(-40 * 24 * time.Hour)},
			{Kind: DanglingWorkspace, Name: "new", SizeBytes: 200, Verified: true, Modified: now.Add(-2 * 24 * time.Hour)},
			{Kind: DanglingRegistry, Name: "unknown", SizeBytes: 10, Verified: true, Modified: time.Time{}},
		},
	}
	buildDanglingCategories(report)
	if report.TotalSizeBytes != 310 {
		t.Fatalf("pre-filter total = %d, want 310", report.TotalSizeBytes)
	}

	applyDanglingOptions(report, DanglingOptions{OlderThan: 30 * 24 * time.Hour})

	if len(report.Items) != 1 || report.Items[0].Name != "old" {
		t.Fatalf("filtered items = %+v, want only old", report.Items)
	}
	if report.TotalSizeBytes != 100 {
		t.Errorf("filtered total = %d, want 100", report.TotalSizeBytes)
	}
	if report.OlderThanSeconds != int64((30*24*time.Hour)/time.Second) {
		t.Errorf("OlderThanSeconds = %d", report.OlderThanSeconds)
	}
	for _, cat := range report.Categories {
		if cat.Kind == DanglingWorkspace && cat.Count != 1 {
			t.Errorf("workspace category count = %d, want 1", cat.Count)
		}
		if cat.Kind == DanglingRegistry && cat.Count != 0 {
			t.Errorf("registry category count = %d, want 0", cat.Count)
		}
	}
}

func TestTombstoneProvidesOwnershipEvidence(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	vmDir := dockerVMDir()
	if err := os.MkdirAll(vmDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(vm): %v", err)
	}

	const name = "cloma-tomb"
	if err := StoreMetadata(name, "/ws/tomb", "claude"); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}
	if err := WriteTombstone(name); err != nil {
		t.Fatalf("WriteTombstone: %v", err)
	}
	// The registry entry is deliberately removed: the tombstone alone must
	// remain as the ownership proof.
	if err := RemoveStoredWorkspace(name); err != nil {
		t.Fatalf("RemoveStoredWorkspace: %v", err)
	}
	record, err := HasTombstone(name)
	if err != nil {
		t.Fatalf("HasTombstone: %v", err)
	}
	if record == nil {
		t.Fatal("tombstone was not written")
	}
	if record.Workspace != "/ws/tomb" || record.Agent != "claude" || record.RemovedAt.IsZero() {
		t.Fatalf("unexpected tombstone record: %+v", record)
	}

	dir := filepath.Join(vmDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(vmdir): %v", err)
	}
	report := scanDangling(context.Background(), nil)
	var found *DanglingItem
	for i := range report.Items {
		if report.Items[i].Kind == DanglingVM && report.Items[i].Name == name {
			found = &report.Items[i]
		}
	}
	if found == nil {
		t.Fatalf("VM item for %s not found in %+v", name, report.Items)
	}
	if !found.Verified {
		t.Error("VM item verified = false, want true via tombstone")
	}
	if !strings.Contains(found.Evidence, "tombstone") {
		t.Errorf("evidence = %q, want tombstone", found.Evidence)
	}

	// Recreating the sandbox clears the tombstone; the registry is now proof.
	if err := StoreMetadata(name, "/ws/tomb", "claude"); err != nil {
		t.Fatalf("StoreMetadata (recreate): %v", err)
	}
	if record, _ := HasTombstone(name); record != nil {
		t.Errorf("tombstone still present after recreate: %+v", record)
	}
}

func TestAllDanglingKindsExcludesUnverified(t *testing.T) {
	kinds := AllDanglingKinds()
	sawVM := false
	for _, kind := range kinds {
		if kind == DanglingVMUnverified {
			t.Error("AllDanglingKinds included unverified VM state")
		}
		if kind == DanglingVM {
			sawVM = true
		}
	}
	if !sawVM {
		t.Error("AllDanglingKinds did not include verified VM state")
	}
}

func TestParseDanglingKindsRejectsUnverified(t *testing.T) {
	if _, err := ParseDanglingKinds([]string{"vm-unverified"}); err == nil {
		t.Error("ParseDanglingKinds accepted unverified VM state")
	}
}
