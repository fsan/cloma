package sandbox

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// withTempHome sets the HOME environment variable to a temp directory for the
// duration of a test so registry functions read/write to an isolated location.
// It returns the temp home path and a cleanup function.
func withTempHome(t *testing.T) (string, func()) {
	t.Helper()
	origHome, hadHome := os.LookupEnv("HOME")

	dir, err := os.MkdirTemp("", "cloma-registry-test-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	os.Setenv("HOME", dir)

	cleanup := func() {
		if hadHome {
			os.Setenv("HOME", origHome)
		} else {
			os.Unsetenv("HOME")
		}
		os.RemoveAll(dir)
	}
	return dir, cleanup
}

func TestFindByWorkspace(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	wsA := "/Users/test/project-a"
	wsB := "/Users/test/project-b"

	// Store two sandbox entries: one label-based, one path-based.
	if err := StoreWorkspace("cloma-instance1", wsA); err != nil {
		t.Fatalf("StoreWorkspace: %v", err)
	}
	if err := StoreWorkspace("cloma-myproject-a1b2c3d4", wsB); err != nil {
		t.Fatalf("StoreWorkspace: %v", err)
	}

	// Exact match for workspace A → label-based sandbox.
	got, err := FindByWorkspace(wsA)
	if err != nil {
		t.Fatalf("FindByWorkspace(%q) error: %v", wsA, err)
	}
	if got != "cloma-instance1" {
		t.Errorf("FindByWorkspace(%q) = %q, want %q", wsA, got, "cloma-instance1")
	}

	// Exact match for workspace B → path-based sandbox.
	got, err = FindByWorkspace(wsB)
	if err != nil {
		t.Fatalf("FindByWorkspace(%q) error: %v", wsB, err)
	}
	if got != "cloma-myproject-a1b2c3d4" {
		t.Errorf("FindByWorkspace(%q) = %q, want %q", wsB, got, "cloma-myproject-a1b2c3d4")
	}

	// No match for unknown workspace.
	got, err = FindByWorkspace("/nonexistent")
	if err != nil {
		t.Fatalf("FindByWorkspace(/nonexistent) error: %v", err)
	}
	if got != "" {
		t.Errorf("FindByWorkspace(/nonexistent) = %q, want empty", got)
	}
}

func TestFindUniqueByWorkspace(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	ws := "/Users/test/shared"

	if err := StoreWorkspace("cloma-one", ws); err != nil {
		t.Fatalf("StoreWorkspace: %v", err)
	}
	if got, err := FindUniqueByWorkspace(ws); err != nil || got != "cloma-one" {
		t.Fatalf("FindUniqueByWorkspace with one match = %q, %v; want cloma-one", got, err)
	}

	if err := StoreWorkspace("cloma-two", ws); err != nil {
		t.Fatalf("StoreWorkspace: %v", err)
	}
	if got, err := FindUniqueByWorkspace(ws); err != nil || got != "" {
		t.Errorf("FindUniqueByWorkspace with two matches = %q, %v; want empty", got, err)
	}
}

func TestFindByWorkspaceEmptyRegistry(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	// No entries at all — should return "" with no error.
	got, err := FindByWorkspace("/some/path")
	if err != nil {
		t.Fatalf("FindByWorkspace error on empty registry: %v", err)
	}
	if got != "" {
		t.Errorf("FindByWorkspace on empty registry = %q, want empty", got)
	}
}

func TestFindByWorkspaceIgnoresNonClomaEntries(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	// Manually create a non-cloma entry in the registry dir.
	regDir := filepath.Join(home, ".cloma", sandboxRegistryDir)
	if err := os.MkdirAll(regDir, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(regDir, "other-sandbox"), []byte("/some/path"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Should not match non-cloma entries.
	got, err := FindByWorkspace("/some/path")
	if err != nil {
		t.Fatalf("FindByWorkspace error: %v", err)
	}
	if got != "" {
		t.Errorf("FindByWorkspace matched non-cloma entry: %q", got)
	}
}

// TestStoreMetadataRecordsAgentAndCreated verifies that StoreMetadata persists
// the agent and creation time alongside the workspace path.
func TestStoreMetadataRecordsAgentAndCreated(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	const name = "cloma-meta-test"
	const ws = "/Users/test/project"
	const agent = "grok"

	before := time.Now().Truncate(time.Second)
	if err := StoreMetadata(name, ws, agent); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}

	gotWs, err := GetStoredWorkspace(name)
	if err != nil {
		t.Fatalf("GetStoredWorkspace: %v", err)
	}
	if gotWs != ws {
		t.Errorf("workspace = %q, want %q", gotWs, ws)
	}

	gotAgent, err := GetStoredAgent(name)
	if err != nil {
		t.Fatalf("GetStoredAgent: %v", err)
	}
	if gotAgent != agent {
		t.Errorf("agent = %q, want %q", gotAgent, agent)
	}

	created, err := GetCreationTime(name)
	if err != nil {
		t.Fatalf("GetCreationTime: %v", err)
	}
	if created.IsZero() {
		t.Fatal("creation time is zero")
	}
	if created.Before(before) {
		t.Errorf("creation time %v is before store time %v", created, before)
	}
}

// TestStoreMetadataPreservesAgentOnReuse verifies that calling StoreMetadata
// with an empty agent on an existing record preserves the previously recorded
// agent (so a reuse-run that doesn't pass --agent doesn't wipe the metadata).
func TestStoreMetadataPreservesAgentOnReuse(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	const name = "cloma-reuse-test"
	const ws = "/Users/test/project"

	if err := StoreMetadata(name, ws, "claude"); err != nil {
		t.Fatalf("StoreMetadata (initial): %v", err)
	}
	original, _ := GetCreationTime(name)

	// Small delay so a new creation time would be distinguishable.
	time.Sleep(20 * time.Millisecond)

	// Reuse with empty agent — should preserve "claude" and the original time.
	if err := StoreMetadata(name, ws, ""); err != nil {
		t.Fatalf("StoreMetadata (reuse): %v", err)
	}

	gotAgent, err := GetStoredAgent(name)
	if err != nil {
		t.Fatalf("GetStoredAgent: %v", err)
	}
	if gotAgent != "claude" {
		t.Errorf("agent after reuse = %q, want %q", gotAgent, "claude")
	}

	created, _ := GetCreationTime(name)
	if !created.Equal(original) {
		t.Errorf("creation time changed after reuse: got %v, want %v", created, original)
	}
}

// TestReadMetaLegacyPlainText verifies that old registry files containing only
// the workspace path as plain text are read correctly (backward compatibility).
func TestStoreAndGetTemplate(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	if err := StoreMetadata("cloma-tpl", "/ws", "claude"); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}
	info := &TemplateInfo{
		Name:      "my-claude",
		Source:    "/tmp/my-claude",
		Hash:      "0123456789abcdef0123",
		AppliedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := StoreTemplate("cloma-tpl", info); err != nil {
		t.Fatalf("StoreTemplate: %v", err)
	}

	got, err := GetStoredTemplate("cloma-tpl")
	if err != nil {
		t.Fatalf("GetStoredTemplate: %v", err)
	}
	if got == nil || got.Name != info.Name || got.Hash != info.Hash {
		t.Fatalf("GetStoredTemplate = %+v, want %+v", got, info)
	}
	if got.ShortHash() != "0123456789ab" {
		t.Errorf("ShortHash = %q", got.ShortHash())
	}

	// Storing the template must not disturb the workspace or agent.
	if ws, _ := GetStoredWorkspace("cloma-tpl"); ws != "/ws" {
		t.Errorf("workspace = %q, want /ws", ws)
	}
	if agent, _ := GetStoredAgent("cloma-tpl"); agent != "claude" {
		t.Errorf("agent = %q, want claude", agent)
	}

	// Clearing the template removes it.
	if err := StoreTemplate("cloma-tpl", nil); err != nil {
		t.Fatalf("clear StoreTemplate: %v", err)
	}
	if got, _ := GetStoredTemplate("cloma-tpl"); got != nil {
		t.Errorf("template not cleared: %+v", got)
	}
}

func TestReadMetaLegacyPlainText(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	const name = "cloma-legacy"
	const ws = "/Users/test/legacy-project"

	// Write a legacy plain-text file (no JSON envelope).
	regDir := filepath.Join(home, ".cloma", sandboxRegistryDir)
	if err := os.MkdirAll(regDir, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(regDir, name), []byte(ws), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	gotWs, err := GetStoredWorkspace(name)
	if err != nil {
		t.Fatalf("GetStoredWorkspace: %v", err)
	}
	if gotWs != ws {
		t.Errorf("legacy workspace = %q, want %q", gotWs, ws)
	}

	gotAgent, err := GetStoredAgent(name)
	if err != nil {
		t.Fatalf("GetStoredAgent: %v", err)
	}
	if gotAgent != "" {
		t.Errorf("legacy agent = %q, want empty", gotAgent)
	}

	// Creation time should fall back to the file's modification time.
	created, err := GetCreationTime(name)
	if err != nil {
		t.Fatalf("GetCreationTime: %v", err)
	}
	if created.IsZero() {
		t.Error("legacy creation time should fall back to file mtime, got zero")
	}
}

func TestTouchSandboxUpdatesLastUsed(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	const name = "cloma-touch"
	const ws = "/Users/test/touch-project"
	if err := StoreMetadata(name, ws, "claude"); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}

	// Move LastUsed into the past so the update is observable.
	meta, err := readMeta(name)
	if err != nil {
		t.Fatalf("readMeta: %v", err)
	}
	old := time.Now().Add(-48 * time.Hour)
	meta.LastUsed = old
	if err := writeMeta(name, meta); err != nil {
		t.Fatalf("writeMeta: %v", err)
	}

	if err := TouchSandbox(name); err != nil {
		t.Fatalf("TouchSandbox: %v", err)
	}
	lastUsed, err := GetLastUsed(name)
	if err != nil {
		t.Fatalf("GetLastUsed: %v", err)
	}
	if !lastUsed.After(old) {
		t.Fatalf("LastUsed = %v, want after %v", lastUsed, old)
	}

	// Touch must not clobber the other fields.
	if got, _ := GetStoredWorkspace(name); got != ws {
		t.Errorf("workspace after touch = %q, want %q", got, ws)
	}
	if got, _ := GetStoredAgent(name); got != "claude" {
		t.Errorf("agent after touch = %q, want claude", got)
	}

	// Missing registry entries are a no-op.
	if err := TouchSandbox("cloma-missing"); err != nil {
		t.Errorf("TouchSandbox(missing) = %v, want nil", err)
	}
}

func TestStoredPortsRoundTrip(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	const name = "cloma-ports"
	if err := StoreMetadata(name, "/ws", "claude"); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}

	port := PublishedPort{HostPort: 8080, SandboxPort: 3000, Protocol: "tcp4"}
	if err := AddStoredPort(name, port); err != nil {
		t.Fatalf("AddStoredPort: %v", err)
	}
	// Adding the same tuple replaces rather than duplicates.
	if err := AddStoredPort(name, port); err != nil {
		t.Fatalf("AddStoredPort (second): %v", err)
	}
	ports, err := GetStoredPorts(name)
	if err != nil {
		t.Fatalf("GetStoredPorts: %v", err)
	}
	if len(ports) != 1 || ports[0].HostPort != 8080 || ports[0].SandboxPort != 3000 {
		t.Fatalf("ports = %+v, want one 8080->3000 mapping", ports)
	}

	// Updating one section preserves the ports.
	if err := StoreNetworkPolicy(name, &NetworkPolicy{Allow: &PolicyAllow{HostPorts: []int{11434}}}); err != nil {
		t.Fatalf("StoreNetworkPolicy: %v", err)
	}
	if ports, _ := GetStoredPorts(name); len(ports) != 1 {
		t.Errorf("ports lost after policy update: %+v", ports)
	}

	if err := RemoveStoredPort(name, 8080, 3000, "tcp4"); err != nil {
		t.Fatalf("RemoveStoredPort: %v", err)
	}
	if ports, _ := GetStoredPorts(name); len(ports) != 0 {
		t.Errorf("ports after removal = %+v, want none", ports)
	}
}

func TestRemoveWritesOwnershipTombstone(t *testing.T) {
	home, cleanup := withTempHome(t)
	defer cleanup()

	// A tiny fake backend makes Remove's rm call deterministic without sbx.
	binDir := filepath.Join(home, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(bin): %v", err)
	}
	script := filepath.Join(binDir, "sbx")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(sbx): %v", err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	const name = "cloma-remove-tombstone"
	if err := StoreMetadata(name, "/ws/remove", "claude"); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}
	if err := Remove(name); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	// The registry is gone but the tombstone proves cloma owned it.
	if ws, _ := GetStoredWorkspace(name); ws != "" {
		t.Errorf("registry entry survived Remove: %q", ws)
	}
	record, err := HasTombstone(name)
	if err != nil {
		t.Fatalf("HasTombstone: %v", err)
	}
	if record == nil {
		t.Fatal("Remove did not write an ownership tombstone")
	}
	if record.Workspace != "/ws/remove" || record.Agent != "claude" || record.RemovedAt.IsZero() {
		t.Errorf("unexpected tombstone: %+v", record)
	}
}

func TestStoreAndGetRunConfig(t *testing.T) {
	_, cleanup := withTempHome(t)
	defer cleanup()

	const name = "cloma-run-config"
	const ws = "/Users/test/project"
	if err := StoreMetadata(name, ws, AgentClaude); err != nil {
		t.Fatalf("StoreMetadata: %v", err)
	}
	// Fields unrelated to the run config must survive its update.
	if err := StoreNetworkPolicy(name, &NetworkPolicy{Allow: &PolicyAllow{HostPorts: []int{11434}}}); err != nil {
		t.Fatalf("StoreNetworkPolicy: %v", err)
	}
	if err := StoreTemplate(name, &TemplateInfo{Name: "tpl", Hash: "abc"}); err != nil {
		t.Fatalf("StoreTemplate: %v", err)
	}
	if err := StorePorts(name, []PublishedPort{{HostPort: 8080, SandboxPort: 3000, Protocol: "tcp4"}}); err != nil {
		t.Fatalf("StorePorts: %v", err)
	}

	want := RunConfig{
		Model:      "deepseek-v4.1-flash:1017-cloud",
		Agent:      AgentPi,
		OllamaPort: 11434,
		Flags:      "--verbose",
	}
	if err := StoreRunConfig(name, want); err != nil {
		t.Fatalf("StoreRunConfig: %v", err)
	}
	got, err := GetRunConfig(name)
	if err != nil {
		t.Fatalf("GetRunConfig: %v", err)
	}
	if got != want {
		t.Errorf("GetRunConfig = %+v, want %+v", got, want)
	}

	meta, err := GetMetadata(name)
	if err != nil {
		t.Fatalf("GetMetadata: %v", err)
	}
	if meta.Workspace != ws || meta.Agent != AgentPi {
		t.Errorf("metadata workspace/agent = %q/%q, want %q/%q", meta.Workspace, meta.Agent, ws, AgentPi)
	}
	if meta.NetworkPolicy == nil || meta.Template == nil || len(meta.Ports) != 1 {
		t.Errorf("run config update lost unrelated metadata: %+v", meta)
	}

	// A missing record yields an empty config, not an error.
	empty, err := GetRunConfig("cloma-missing")
	if err != nil || empty != (RunConfig{}) {
		t.Errorf("GetRunConfig(missing) = %+v, %v; want empty", empty, err)
	}
}
