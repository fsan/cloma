package sandbox

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fsan/cloma/internal/workspace"
)

// writeFakeSBX installs a fake `sbx` that keeps a tiny sandbox table in the
// file named by FAKE_SBX_STATE, appends every invocation to FAKE_SBX_LOG, and
// succeeds at the subcommands Rename uses.
func writeFakeSBX(t *testing.T, dir string) {
	t.Helper()
	script := `#!/bin/sh
state="${FAKE_SBX_STATE:?}"
log="${FAKE_SBX_LOG:?}"
echo "$*" >> "$log"
if [ "$1" = "--no-input" ]; then shift; fi
cmd="$1"
shift
case "$cmd" in
  ls)
    printf '{"sandboxes":['
    first=1
    while read -r name status; do
      [ -z "$name" ] && continue
      if [ "$first" -eq 0 ]; then printf ','; fi
      first=0
      printf '{"name":"%s","status":"%s"}' "$name" "$status"
    done < "$state"
    printf ']}\n'
    ;;
  create)
    name=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --name) name="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    echo "$name running" >> "$state"
    ;;
  stop)
    sed -i "s/^$1 running\$/$1 stopped/" "$state" 2>/dev/null || true
    ;;
  rm)
    name=""
    for a in "$@"; do name="$a"; done
    grep -v "^$name " "$state" > "$state.tmp" || true
    mv "$state.tmp" "$state"
    ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake sbx: %v", err)
	}
}

// renameFixture sets HOME, PATH and the fake backend state for a rename test
// and returns the log path and a function to seed the fake sandbox table.
func renameFixture(t *testing.T, sandboxes ...string) (home, logPath string, setSandboxes func([]string)) {
	t.Helper()
	home, cleanup := withTempHome(t)
	t.Cleanup(cleanup)

	binDir := t.TempDir()
	writeFakeSBX(t, binDir)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "sandboxes")
	logPath = filepath.Join(stateDir, "log")
	t.Setenv("FAKE_SBX_STATE", statePath)
	t.Setenv("FAKE_SBX_LOG", logPath)

	setSandboxes = func(names []string) {
		var b strings.Builder
		for _, name := range names {
			// An entry may already carry its status ("cloma-old stopped").
			if strings.ContainsRune(name, ' ') {
				b.WriteString(name)
				b.WriteString("\n")
				continue
			}
			b.WriteString(name)
			b.WriteString(" running\n")
		}
		if err := os.WriteFile(statePath, []byte(b.String()), 0644); err != nil {
			t.Fatalf("failed to seed fake sandbox state: %v", err)
		}
	}
	setSandboxes(sandboxes)
	return home, logPath, setSandboxes
}

func TestRenamePreservesClomaMetadata(t *testing.T) {
	_, logPath, _ := renameFixture(t, "cloma-old", "cloma-unrelated")

	ws := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(ws, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	created := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	lastUsed := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	policy := &NetworkPolicy{Allow: &PolicyAllow{HostPorts: []int{11434, 8881}, Domains: []string{"api.github.com"}}}
	tmpl := &TemplateInfo{Name: "my-claude", Source: "/tmp/my-claude", Hash: "0123456789abcdef"}
	ports := []PublishedPort{{HostPort: 8080, SandboxPort: 3000, Protocol: "tcp4"}}
	meta := sandboxMeta{
		Workspace:     ws,
		Agent:         AgentGrok,
		Created:       created,
		LastUsed:      lastUsed,
		NetworkPolicy: policy,
		Template:      tmpl,
		Ports:         ports,
	}
	if err := writeMeta("cloma-old", meta); err != nil {
		t.Fatalf("writeMeta: %v", err)
	}

	result, err := Rename("cloma-old", "cloma-new", RenameOptions{OllamaPort: 11434})
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if result.OldName != "cloma-old" || result.NewName != "cloma-new" {
		t.Errorf("result names = %q -> %q", result.OldName, result.NewName)
	}
	if result.Workspace != ws || result.PreviousWorkspace != ws {
		t.Errorf("result workspace = %q (previous %q), want %q", result.Workspace, result.PreviousWorkspace, ws)
	}
	if result.Agent != AgentGrok {
		t.Errorf("result agent = %q, want %q", result.Agent, AgentGrok)
	}
	if !result.WasRunning {
		t.Errorf("result WasRunning = false, want true")
	}

	got, err := GetMetadata("cloma-new")
	if err != nil {
		t.Fatalf("GetMetadata(new): %v", err)
	}
	if got.Workspace != ws || got.Agent != AgentGrok {
		t.Errorf("new metadata = workspace %q agent %q, want %q/%q", got.Workspace, got.Agent, ws, AgentGrok)
	}
	if !got.Created.Equal(created) {
		t.Errorf("new Created = %v, want %v", got.Created, created)
	}
	if !reflect.DeepEqual(got.NetworkPolicy, policy) {
		t.Errorf("new NetworkPolicy = %+v, want %+v", got.NetworkPolicy, policy)
	}
	if !reflect.DeepEqual(got.Template, tmpl) {
		t.Errorf("new Template = %+v, want %+v", got.Template, tmpl)
	}
	if !reflect.DeepEqual(got.Ports, ports) {
		t.Errorf("new Ports = %+v, want %+v", got.Ports, ports)
	}
	if got.LastUsed.IsZero() {
		t.Errorf("new LastUsed is zero")
	}

	old, err := GetMetadata("cloma-old")
	if err != nil {
		t.Fatalf("GetMetadata(old): %v", err)
	}
	if old.Workspace != "" {
		t.Errorf("old metadata still present: %+v", old)
	}
	if record, err := HasTombstone("cloma-old"); err != nil || record == nil {
		t.Errorf("old tombstone = %+v, %v; want an ownership record", record, err)
	}

	// The default path snapshots the stopped sandbox, creates the replacement
	// from the snapshot, removes the snapshot, removes the old sandbox, and
	// only then re-publishes the host port the old sandbox used to own.
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read fake log: %v", err)
	}
	log := string(logData)
	save := strings.Index(log, "--no-input template save cloma-old cloma-rename:")
	create := strings.Index(log, "create --name cloma-new --pull never -t cloma-rename:")
	rmSnapshot := strings.Index(log, "template rm --force cloma-rename:")
	remove := strings.Index(log, "rm --force cloma-old")
	publish := strings.Index(log, "port publish cloma-new 8080:3000/tcp4")
	if save < 0 || create < 0 || rmSnapshot < 0 || remove < 0 || publish < 0 {
		t.Fatalf("missing expected commands in log:\n%s", log)
	}
	if !(save < create && create < rmSnapshot && rmSnapshot < remove && remove < publish) {
		t.Errorf("commands out of order (save=%d create=%d rmSnapshot=%d remove=%d publish=%d):\n%s",
			save, create, rmSnapshot, remove, publish, log)
	}
	if strings.Contains(log, "SCRIPT_B64") {
		t.Errorf("snapshot rename should not re-provision the replacement:\n%s", log)
	}
	if !result.DataPreserved {
		t.Errorf("result.DataPreserved = false, want true for the snapshot path")
	}
}

func TestRenameValidation(t *testing.T) {
	_, _, _ = renameFixture(t, "cloma-old", "cloma-taken")

	if _, err := Rename("cloma-old", "cloma-old", RenameOptions{}); err == nil {
		t.Error("renaming to the same name should fail")
	}
	if _, err := Rename("cloma-missing", "cloma-new", RenameOptions{}); err == nil {
		t.Error("renaming a missing sandbox should fail")
	}
	if _, err := Rename("cloma-old", "cloma-taken", RenameOptions{}); err == nil {
		t.Error("renaming onto an existing sandbox should fail")
	}
	if _, err := Rename("cloma-old", "cloma-new", RenameOptions{}); err == nil {
		t.Error("renaming a sandbox without cloma metadata should fail")
	}
}

func TestRenameRejectsExistingDestination(t *testing.T) {
	_, _, _ = renameFixture(t, "cloma-old", "cloma-new")
	if _, err := Rename("cloma-old", "cloma-new", RenameOptions{}); err == nil {
		t.Fatal("Rename should refuse an existing destination")
	}
}

func TestRenameMovesEphemeralWorkspace(t *testing.T) {
	home, _, _ := renameFixture(t, "cloma-old")

	oldPath := filepath.Join(home, ".cloma", workspace.TmpfsSubDir, "cloma-old")
	if err := os.MkdirAll(oldPath, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(oldPath, "scratch.txt"), []byte("data"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := writeMeta("cloma-old", sandboxMeta{Workspace: oldPath, Agent: AgentClaude}); err != nil {
		t.Fatalf("writeMeta: %v", err)
	}

	result, err := Rename("cloma-old", "cloma-new", RenameOptions{})
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	newPath := filepath.Join(home, ".cloma", workspace.TmpfsSubDir, "cloma-new")
	if result.Workspace != newPath {
		t.Errorf("workspace = %q, want %q", result.Workspace, newPath)
	}
	if data, err := os.ReadFile(filepath.Join(newPath, "scratch.txt")); err != nil || string(data) != "data" {
		t.Errorf("moved workspace contents = %q, %v; want %q", data, err, "data")
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Errorf("old ephemeral workspace still exists after rename")
	}
}

func TestRenameLeavesStoppedSandboxStopped(t *testing.T) {
	_, logPath, _ := renameFixture(t, "cloma-old stopped")

	ws := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(ws, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := writeMeta("cloma-old", sandboxMeta{Workspace: ws, Agent: AgentClaude}); err != nil {
		t.Fatalf("writeMeta: %v", err)
	}

	result, err := Rename("cloma-old", "cloma-new", RenameOptions{})
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if result.WasRunning {
		t.Fatalf("WasRunning = true, want false for a stopped sandbox")
	}

	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read fake log: %v", err)
	}
	log := string(logData)
	// Creation and provisioning boot the replacement, so a rename of a stopped
	// sandbox must stop it again afterwards.
	remove := strings.Index(log, "rm --force cloma-old")
	stopNew := strings.LastIndex(log, "stop cloma-new")
	if stopNew < 0 || stopNew < remove {
		t.Errorf("expected `stop cloma-new` after removing the old sandbox, log:\n%s", log)
	}
}

func TestRenameRebuildSkipsSnapshot(t *testing.T) {
	_, logPath, _ := renameFixture(t, "cloma-old")

	ws := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(ws, 0755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := writeMeta("cloma-old", sandboxMeta{Workspace: ws, Agent: AgentClaude}); err != nil {
		t.Fatalf("writeMeta: %v", err)
	}

	result, err := Rename("cloma-old", "cloma-new", RenameOptions{Rebuild: true})
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if result.DataPreserved {
		t.Errorf("result.DataPreserved = true, want false with --rebuild")
	}

	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read fake log: %v", err)
	}
	log := string(logData)
	if strings.Contains(log, "template save") {
		t.Errorf("--rebuild should not snapshot the sandbox:\n%s", log)
	}
	if !strings.Contains(log, "create --name cloma-new claude "+ws) {
		t.Errorf("missing rebuild create command:\n%s", log)
	}
	if !strings.Contains(log, "SCRIPT_B64") {
		t.Errorf("--rebuild should provision the replacement:\n%s", log)
	}
}

func TestRenameLegacyBackendRequiresRebuild(t *testing.T) {
	dir := t.TempDir()
	writeFakeCLI(t, dir, "docker")
	t.Setenv("PATH", dir)

	_, err := Rename("cloma-old", "cloma-new", RenameOptions{})
	if err == nil {
		t.Fatal("Rename on the legacy backend should require --rebuild")
	}
	if !strings.Contains(err.Error(), "--rebuild") {
		t.Errorf("error = %v; want a --rebuild hint", err)
	}
}
