package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fsan/cloma/internal/sandbox"
)

// TestResolveNamedRunTargetResumesRecordedWorkspace verifies that
// `cloma run --name <sandbox>` resumes an existing sandbox from its recorded
// workspace instead of defaulting to the caller's current directory (which
// made Create rebuild the sandbox).
func TestResolveNamedRunTargetResumesRecordedWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	recorded := filepath.Join(home, "recorded-project")
	if err := os.MkdirAll(recorded, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := sandbox.StoreMetadata("cloma-pi", recorded, sandbox.AgentPi); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}

	cwd := t.TempDir()
	orig, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(cwd); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(orig) })

	name, ws, existing, err := resolveNamedRunTarget("cloma-pi", "")
	if err != nil {
		t.Fatalf("resolveNamedRunTarget: %v", err)
	}
	if name != "cloma-pi" || !existing {
		t.Errorf("name/existing = %q/%v, want cloma-pi/true", name, existing)
	}
	if !samePath(ws, recorded) {
		t.Errorf("workspace = %q, want recorded %q (not cwd %q)", ws, recorded, cwd)
	}

	// An explicit --workspace still wins.
	other := filepath.Join(home, "other-project")
	if err := os.MkdirAll(other, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	_, ws, existing, err = resolveNamedRunTarget("cloma-pi", other)
	if err != nil {
		t.Fatalf("resolveNamedRunTarget(explicit): %v", err)
	}
	if !samePath(ws, other) || !existing {
		t.Errorf("explicit workspace = %q (existing %v), want %q/true", ws, existing, other)
	}

	// A new named sandbox still defaults to the current directory.
	name, ws, existing, err = resolveNamedRunTarget("cloma-new", "")
	if err != nil {
		t.Fatalf("resolveNamedRunTarget(new): %v", err)
	}
	if name != "cloma-new" || existing {
		t.Errorf("name/existing = %q/%v, want cloma-new/false", name, existing)
	}
	if !samePath(ws, cwd) {
		t.Errorf("new named workspace = %q, want cwd %q", ws, cwd)
	}
}

func TestResolveNamedRunTargetRejectsMissingRecordedWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	gone := filepath.Join(home, "deleted-project")
	if err := sandbox.StoreMetadata("cloma-dead", gone, sandbox.AgentPi); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}

	_, _, existing, err := resolveNamedRunTarget("cloma-dead", "")
	if err == nil {
		t.Fatal("resolveNamedRunTarget should fail when the recorded workspace is gone")
	}
	if !existing {
		t.Errorf("existing = false, want true")
	}
	if !strings.Contains(err.Error(), "not accessible") || !strings.Contains(err.Error(), "--workspace") {
		t.Errorf("error = %v; want an actionable not-accessible message", err)
	}
}

// samePath compares paths, resolving symlinks when possible (macOS temp dirs
// live under /var, which is a symlink to /private/var).
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, erra := filepath.EvalSymlinks(a)
	rb, errb := filepath.EvalSymlinks(b)
	return erra == nil && errb == nil && ra == rb
}
