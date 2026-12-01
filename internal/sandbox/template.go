package sandbox

import (
	"bytes"
	"fmt"

	"github.com/fsan/cloma/internal/template"
)

// TemplateStageDir is where cloma stages the template payload inside the
// sandbox. start-agent.sh overlays it onto $HOME on every launch, after the
// generated agent configuration has been written, so the template wins.
const TemplateStageDir = "/home/agent/.cloma/template"

// stageScript replaces any previously staged payload with the archive arriving
// on stdin.
const stageScript = `set -e
d="${HOME}/.cloma/template"
rm -rf "$d"
mkdir -p "$d"
tar -xzf - -C "$d"`

// StageTemplate packages t and copies it into the sandbox's staging directory,
// replacing the payload from any previous run.
func StageTemplate(sandboxName string, t *template.Template) error {
	var buf bytes.Buffer
	if err := t.WriteTarGz(&buf); err != nil {
		return fmt.Errorf("failed to package template %q: %w", t.Name, err)
	}
	if err := ExecStream(sandboxName, "agent", &buf, "sh", "-c", stageScript); err != nil {
		return fmt.Errorf("failed to stage template %q in sandbox %s: %w", t.Name, sandboxName, err)
	}
	return nil
}

// ClearStagedTemplate removes any template payload staged in the sandbox so a
// later launch does not apply a template the user did not ask for.
func ClearStagedTemplate(sandboxName string) error {
	return ExecStream(sandboxName, "agent", nil, "sh", "-c", `rm -rf "${HOME}/.cloma/template"`)
}

// ApplyStagedTemplate overlays an already-staged payload onto the agent home
// immediately. It backs `cloma template apply`; normal launches apply the
// staged payload from inside start-agent.sh.
func ApplyStagedTemplate(sandboxName string) error {
	script := `set -e
d="${HOME}/.cloma/template"
[ -d "$d" ] || { echo "no staged template" >&2; exit 1; }
tar -C "$d" -cf - . | tar -C "${HOME}" -xf -`
	return ExecStream(sandboxName, "agent", nil, "sh", "-c", script)
}
