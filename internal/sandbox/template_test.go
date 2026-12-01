package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	clomatemplate "github.com/fsan/cloma/internal/template"
)

// setupFakeSBX installs a fake sbx executable that records its argv (with a
// record separator, since the stage script contains newlines) and stdin.
func setupFakeSBX(t *testing.T) (argsPath, stdinPath string) {
	t.Helper()
	dir := t.TempDir()
	argsPath = filepath.Join(dir, "args")
	stdinPath = filepath.Join(dir, "stdin")

	script := `#!/bin/sh
printf '%s\036' "$@" > "$FAKE_ARGS_FILE"
/bin/cat > "$FAKE_STDIN_FILE"
`
	if err := os.WriteFile(filepath.Join(dir, "sbx"), []byte(script), 0755); err != nil {
		t.Fatalf("failed to write fake sbx: %v", err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("FAKE_ARGS_FILE", argsPath)
	t.Setenv("FAKE_STDIN_FILE", stdinPath)
	return argsPath, stdinPath
}

func readFakeArgs(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read fake args: %v", err)
	}
	trimmed := strings.TrimSuffix(string(data), "\x1e")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\x1e")
}

func testTemplate(t *testing.T) *clomatemplate.Template {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, ".openclaw", "workspace")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("failed to create template dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("hello\n"), 0644); err != nil {
		t.Fatalf("failed to write template file: %v", err)
	}
	tpl, err := clomatemplate.Resolve(root)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	return tpl
}

func TestStageTemplateUsesPerLaunchTmpDir(t *testing.T) {
	argsPath, stdinPath := setupFakeSBX(t)
	tpl := testTemplate(t)

	stageDir, err := StageTemplate("cloma-demo", tpl)
	if err != nil {
		t.Fatalf("StageTemplate: %v", err)
	}
	if !strings.HasPrefix(stageDir, "/tmp/"+templateStagePrefix) {
		t.Errorf("stage dir = %q, want /tmp/%s*", stageDir, templateStagePrefix)
	}

	args := readFakeArgs(t, argsPath)
	wantPrefix := []string{"exec", "-i", "-u", "agent", "cloma-demo", "sh", "-c"}
	if len(args) != 10 {
		t.Fatalf("sbx args = %q (len %d), want 10", args, len(args))
	}
	for i, want := range wantPrefix {
		if args[i] != want {
			t.Errorf("arg[%d] = %q, want %q", i, args[i], want)
		}
	}
	if args[8] != "sh" || args[9] != stageDir {
		t.Errorf("tail args = %q, want sh %q", args[8:], stageDir)
	}

	script := args[7]
	if !strings.Contains(script, `d="$1"`) {
		t.Errorf("stage script does not take the directory as $1: %q", script)
	}
	if !strings.Contains(script, "cloma-template-*") {
		t.Errorf("stage script does not clean old /tmp payloads: %q", script)
	}
	// The legacy path may be read-only; cleanup must be best-effort.
	if !strings.Contains(script, `rm -rf "$HOME/.cloma/template" >/dev/null 2>&1 || true`) {
		t.Errorf("stage script does not tolerate a read-only legacy path: %q", script)
	}

	stdin, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	if len(stdin) < 2 || stdin[0] != 0x1f || stdin[1] != 0x8b {
		t.Errorf("stdin is not a gzip archive (len %d)", len(stdin))
	}

	// Every launch gets a fresh directory, so a previous (possibly read-only)
	// payload does not need to be removed.
	second, err := StageTemplate("cloma-demo", tpl)
	if err != nil {
		t.Fatalf("second StageTemplate: %v", err)
	}
	if second == stageDir {
		t.Errorf("StageTemplate reused staging dir %q", stageDir)
	}
}

func TestApplyStagedTemplatePassesDir(t *testing.T) {
	argsPath, _ := setupFakeSBX(t)

	stageDir := "/tmp/" + templateStagePrefix + "abc123"
	if err := ApplyStagedTemplate("cloma-demo", stageDir); err != nil {
		t.Fatalf("ApplyStagedTemplate: %v", err)
	}

	args := readFakeArgs(t, argsPath)
	if len(args) != 9 {
		t.Fatalf("sbx args = %q (len %d), want 9", args, len(args))
	}
	if args[0] != "exec" || args[1] != "-u" || args[2] != "agent" || args[3] != "cloma-demo" {
		t.Errorf("prefix args = %q", args[:4])
	}
	if args[8] != stageDir {
		t.Errorf("last arg = %q, want %q", args[8], stageDir)
	}
	if !strings.Contains(args[6], `d="$1"`) || !strings.Contains(args[6], `tar -C "$d"`) {
		t.Errorf("apply script = %q", args[6])
	}
}

func TestApplyStagedTemplateRejectsEmptyDir(t *testing.T) {
	if err := ApplyStagedTemplate("cloma-demo", ""); err == nil {
		t.Fatal("ApplyStagedTemplate with an empty directory should fail")
	}
}

func TestClearStagedTemplateToleratesReadOnlyLegacyPath(t *testing.T) {
	argsPath, _ := setupFakeSBX(t)

	if err := ClearStagedTemplate("cloma-demo"); err != nil {
		t.Fatalf("ClearStagedTemplate: %v", err)
	}
	args := readFakeArgs(t, argsPath)
	script := args[len(args)-1]
	if !strings.Contains(script, `rm -rf "$HOME/.cloma/template" >/dev/null 2>&1 || true`) {
		t.Errorf("clear script does not tolerate a read-only legacy path: %q", script)
	}
}

func TestNewTemplateStageDirIsUnique(t *testing.T) {
	first, err := newTemplateStageDir()
	if err != nil {
		t.Fatalf("newTemplateStageDir: %v", err)
	}
	second, err := newTemplateStageDir()
	if err != nil {
		t.Fatalf("newTemplateStageDir: %v", err)
	}
	if first == second {
		t.Fatalf("newTemplateStageDir returned the same path twice: %q", first)
	}
	for _, dir := range []string{first, second} {
		if !strings.HasPrefix(dir, "/tmp/"+templateStagePrefix) {
			t.Errorf("stage dir = %q", dir)
		}
		if strings.Contains(dir, "..") || strings.Contains(dir, " ") {
			t.Errorf("unsafe stage dir: %q", dir)
		}
	}
}
