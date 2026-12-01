package sandbox

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"github.com/fsan/cloma/internal/template"
)

// templateStagePrefix names the writable per-launch staging directories
// created under /tmp inside the sandbox.
const templateStagePrefix = "cloma-template-"

// templateStageScript extracts the archive arriving on stdin into the fresh
// directory passed as $1.
//
// The destination is under /tmp rather than $HOME/.cloma/template: the latter
// can be read-only, which made `rm -rf` fail with "Read-only file system" and
// aborted the whole launch when resuming such a sandbox. Cleanup of the legacy
// path and of day-old payloads is best-effort and must never fail the launch.
const templateStageScript = `set -e
d="$1"
[ -n "$d" ] || { echo "no template staging directory" >&2; exit 1; }
rm -rf "$d"
mkdir -p "$d"
tar -xzf - -C "$d"
rm -rf "$HOME/.cloma/template" >/dev/null 2>&1 || true
find /tmp -maxdepth 1 -type d -name 'cloma-template-*' -mmin +1440 -exec rm -rf {} + 2>/dev/null || true`

// clearTemplateScript removes the legacy payload and day-old staging
// directories. The legacy removal is best-effort because that path may be a
// read-only mount.
const clearTemplateScript = `rm -rf "$HOME/.cloma/template" >/dev/null 2>&1 || true
find /tmp -maxdepth 1 -type d -name 'cloma-template-*' -mmin +1440 -exec rm -rf {} + 2>/dev/null || true`

// applyTemplateScript overlays a staged payload (passed as $1) onto $HOME.
const applyTemplateScript = `set -e
d="$1"
[ -n "$d" ] || { echo "no template staging directory" >&2; exit 1; }
[ -d "$d" ] || { echo "no staged template at $d" >&2; exit 1; }
tar -C "$d" -cf - . | tar -C "${HOME}" -xf -`

// newTemplateStageDir returns a unique staging path under /tmp.
func newTemplateStageDir() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("failed to generate template staging directory: %w", err)
	}
	return "/tmp/" + templateStagePrefix + hex.EncodeToString(raw[:]), nil
}

// StageTemplate packages t and copies it into the sandbox, returning the
// in-sandbox directory that holds the payload. The directory is unique per
// launch, so a previous payload — possibly on a read-only mount — never has to
// be removed before staging.
func StageTemplate(sandboxName string, t *template.Template) (string, error) {
	var buf bytes.Buffer
	if err := t.WriteTarGz(&buf); err != nil {
		return "", fmt.Errorf("failed to package template %q: %w", t.Name, err)
	}

	stageDir, err := newTemplateStageDir()
	if err != nil {
		return "", err
	}
	// The extra "sh" sets $0; stageDir arrives as $1.
	if err := ExecStream(sandboxName, "agent", &buf, "sh", "-c", templateStageScript, "sh", stageDir); err != nil {
		return "", fmt.Errorf("failed to stage template %q in sandbox %s: %w", t.Name, sandboxName, err)
	}
	return stageDir, nil
}

// ClearStagedTemplate removes the legacy payload and old staging directories
// so a later launch does not apply a template the user did not ask for.
func ClearStagedTemplate(sandboxName string) error {
	return ExecStream(sandboxName, "agent", nil, "sh", "-c", clearTemplateScript)
}

// ApplyStagedTemplate overlays an already-staged payload onto the agent home
// immediately. It backs `cloma template apply`; normal launches apply the
// staged payload from inside start-agent.sh.
func ApplyStagedTemplate(sandboxName, stageDir string) error {
	if stageDir == "" {
		return fmt.Errorf("no staged template directory")
	}
	// The extra "sh" sets $0; stageDir arrives as $1.
	return ExecStream(sandboxName, "agent", nil, "sh", "-c", applyTemplateScript, "sh", stageDir)
}
