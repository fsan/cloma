package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsan/cloma/internal/sandbox"
	clomatemplate "github.com/fsan/cloma/internal/template"
	"github.com/spf13/cobra"
)

var (
	templateImportName  string
	templateImportForce bool

	templateExportName    string
	templateExportAgent   string
	templateExportPaths   []string
	templateExportForce   bool
	templateExportSecrets bool

	templateRemoveForce bool
)

// templateCmd is the parent for template management commands.
var templateCmd = &cobra.Command{
	Use:   "template",
	Short: "Manage post-create template layers",
	Long: `Manage cloma templates.

A template is a directory (or a .zip of one) whose contents mirror the agent
user's home inside a sandbox. cloma stages it in the sandbox and applies it on
every launch, after the agent's generated configuration is written, so template
files win.

Templates are resolved from ~/.cloma/templates/<name> or from any directory or
.zip path passed explicitly. Templates are never discovered from the workspace
automatically.

Examples:
  cloma run --template my-claude
  cloma template list
  cloma template export my-sandbox --name my-claude
  cloma template import ./team-setup.zip --name team-setup`,
}

var templateListCmd = &cobra.Command{
	Use:   "list",
	Short: "List templates in ~/.cloma/templates",
	RunE:  runTemplateList,
}

var templateShowCmd = &cobra.Command{
	Use:   "show <name|path>",
	Short: "Show a template's manifest and files",
	Args:  cobra.ExactArgs(1),
	RunE:  runTemplateShow,
}

var templateNewCmd = &cobra.Command{
	Use:   "new <name>",
	Short: "Create an empty template in the registry",
	Args:  cobra.ExactArgs(1),
	RunE:  runTemplateNew,
}

var templateImportCmd = &cobra.Command{
	Use:   "import <path>",
	Short: "Import a directory or .zip into the template registry",
	Args:  cobra.ExactArgs(1),
	RunE:  runTemplateImport,
}

var templateExportCmd = &cobra.Command{
	Use:   "export <sandbox>",
	Short: "Export an existing sandbox's agent configuration as a template",
	Long: `Export a running or stopped sandbox's agent configuration into a template.

By default the agent's config directory is captured (for example ~/.claude for
Claude Code) with credential-like files, caches, logs, and session transcripts
excluded. Use --path to add in-sandbox paths and --include-secrets to disable
the secret filter (dangerous: review the result before sharing).

Examples:
  cloma template export my-sandbox --name my-claude
  cloma template export my-sandbox --name my-claude --path ~/.claude/skills`,
	Args: cobra.ExactArgs(1),
	RunE: runTemplateExport,
}

var templateApplyCmd = &cobra.Command{
	Use:   "apply <sandbox> <name|path>",
	Short: "Apply a template to an existing sandbox now",
	Long: `Stage a template in an existing sandbox and overlay it onto the agent home
immediately. Normal launches apply the staged template automatically; this
command is for applying a changed template without relaunching the agent.`,
	Args: cobra.ExactArgs(2),
	RunE: runTemplateApply,
}

var templateRemoveCmd = &cobra.Command{
	Use:   "rm <name>",
	Short: "Remove a template from the registry",
	Args:  cobra.ExactArgs(1),
	RunE:  runTemplateRemove,
}

func init() {
	rootCmd.AddCommand(templateCmd)
	templateCmd.AddCommand(templateListCmd)
	templateCmd.AddCommand(templateShowCmd)
	templateCmd.AddCommand(templateNewCmd)
	templateCmd.AddCommand(templateImportCmd)
	templateCmd.AddCommand(templateExportCmd)
	templateCmd.AddCommand(templateApplyCmd)
	templateCmd.AddCommand(templateRemoveCmd)

	templateImportCmd.Flags().StringVar(&templateImportName, "name", "", "Registry name for the imported template (default: manifest name or source basename)")
	templateImportCmd.Flags().BoolVar(&templateImportForce, "force", false, "Overwrite an existing template with the same name")

	templateExportCmd.Flags().StringVar(&templateExportName, "name", "", "Registry name for the exported template (default: <sandbox>-template)")
	templateExportCmd.Flags().StringVar(&templateExportAgent, "agent", "", "Agent whose configuration to export (default: the agent recorded for the sandbox)")
	templateExportCmd.Flags().StringArrayVar(&templateExportPaths, "path", nil, "Additional in-sandbox path to export (repeatable)")
	templateExportCmd.Flags().BoolVar(&templateExportForce, "force", false, "Overwrite an existing template with the same name")
	templateExportCmd.Flags().BoolVar(&templateExportSecrets, "include-secrets", false, "Do not filter credential-like files (review before sharing)")

	templateRemoveCmd.Flags().BoolVar(&templateRemoveForce, "force", false, "Remove without confirmation")
}

// templateJSON is the display/JSON shape used by template list and show.
type templateJSON struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Version     string   `json:"version,omitempty"`
	Agents      []string `json:"agents,omitempty"`
	Hash        string   `json:"hash"`
	Source      string   `json:"source"`
	Registry    bool     `json:"registry"`
	Files       []string `json:"files,omitempty"`
}

func toTemplateJSON(t *clomatemplate.Template, withFiles bool) templateJSON {
	out := templateJSON{
		Name:        t.Name,
		Description: t.Description,
		Version:     t.Version,
		Agents:      t.Agents,
		Hash:        t.Hash,
		Source:      t.Source,
		Registry:    t.Registry,
	}
	if withFiles {
		if files, err := t.Files(); err == nil {
			out.Files = files
		}
	}
	return out
}

func runTemplateList(cmd *cobra.Command, args []string) error {
	templates, err := clomatemplate.List()
	if err != nil {
		return err
	}

	if jsonOutput {
		out := make([]templateJSON, 0, len(templates))
		for _, t := range templates {
			out = append(out, toTemplateJSON(t, false))
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	if len(templates) == 0 {
		fmt.Printf("No templates in %s.\n", clomatemplate.TemplatesDir())
		fmt.Println("Create one with `cloma template new <name>` or export an existing sandbox.")
		return nil
	}

	fmt.Printf("%-24s %-16s %-20s %s\n", "NAME", "AGENTS", "HASH", "DESCRIPTION")
	fmt.Println(strings.Repeat("-", 100))
	for _, t := range templates {
		agents := strings.Join(t.Agents, ",")
		if agents == "" {
			agents = "any"
		}
		desc := t.Description
		if desc == "" {
			desc = "-"
		}
		hash := t.Hash
		if len(hash) > 12 {
			hash = hash[:12]
		}
		fmt.Printf("%-24s %-16s %-20s %s\n", t.Name, agents, hash, desc)
	}
	return nil
}

func runTemplateShow(cmd *cobra.Command, args []string) error {
	t, err := clomatemplate.Resolve(args[0])
	if err != nil {
		return err
	}
	defer t.Cleanup()

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(toTemplateJSON(t, true))
	}

	fmt.Printf("Name:        %s\n", t.Name)
	if t.Description != "" {
		fmt.Printf("Description: %s\n", t.Description)
	}
	if t.Version != "" {
		fmt.Printf("Version:     %s\n", t.Version)
	}
	agents := strings.Join(t.Agents, ", ")
	if agents == "" {
		agents = "any"
	}
	fmt.Printf("Agents:      %s\n", agents)
	fmt.Printf("Source:      %s\n", t.Source)
	fmt.Printf("Hash:        %s\n", t.Hash)
	files, err := t.Files()
	if err != nil {
		return err
	}
	fmt.Printf("Files (%d):\n", len(files))
	for _, f := range files {
		fmt.Printf("  %s\n", f)
	}
	return nil
}

func runTemplateNew(cmd *cobra.Command, args []string) error {
	name := args[0]
	dir, err := clomatemplate.RegistryPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("template %q already exists at %s", name, dir)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create template directory: %w", err)
	}

	manifest := fmt.Sprintf(`# cloma template manifest (optional).
#
# Everything else in this directory mirrors the agent user's home inside the
# sandbox. For example, a Claude Code setup might contain:
#
#   .claude/settings.json
#   .claude/CLAUDE.md
#   .claude/skills/...
#
# The template is applied on every launch, after generated configuration is
# written, so files here win.
name: %s
description: ""
version: "1"
# agents: [claude, pi]
`, name)
	if err := os.WriteFile(filepath.Join(dir, clomatemplate.ManifestFile), []byte(manifest), 0644); err != nil {
		return fmt.Errorf("failed to write manifest: %w", err)
	}

	fmt.Printf("Created template %q at %s\n", name, dir)
	fmt.Printf("Add files under %s (they mirror the agent home).\n", dir)
	fmt.Printf("Use it with: cloma run --template %s\n", name)
	return nil
}

func runTemplateImport(cmd *cobra.Command, args []string) error {
	src, err := clomatemplate.Resolve(args[0])
	if err != nil {
		return err
	}
	defer src.Cleanup()

	name := templateImportName
	if name == "" {
		name = src.Name
	}
	dest, err := clomatemplate.RegistryPath(name)
	if err != nil {
		return err
	}
	if err := installTemplateDir(src.Root, dest, templateImportForce); err != nil {
		if errors.Is(err, errTemplateExists) {
			return fmt.Errorf("template %q already exists at %s (use --force to overwrite)", name, dest)
		}
		return err
	}

	imported, err := clomatemplate.Resolve(name)
	if err != nil {
		return fmt.Errorf("imported template is invalid: %w", err)
	}
	fmt.Printf("Imported template %q to %s\n", imported.Name, dest)
	fmt.Printf("Hash: %s\n", imported.Hash)
	return nil
}

func runTemplateExport(cmd *cobra.Command, args []string) error {
	sandboxName := args[0]

	exists, err := sandbox.Exists(sandboxName)
	if err != nil {
		return fmt.Errorf("failed to check sandbox: %w", err)
	}
	if !exists {
		return fmt.Errorf("sandbox does not exist: %s", sandboxName)
	}

	agent := templateExportAgent
	if agent == "" {
		agent, _ = sandbox.GetStoredAgent(sandboxName)
	}
	if agent == "" {
		// Legacy sandboxes predate agent recording; claude was the only
		// agent then.
		agent = sandbox.AgentClaude
	}
	agent = sandbox.NormalizeAgent(agent)

	paths, err := clomatemplate.ExportPaths(agent, templateExportPaths)
	if err != nil {
		return err
	}

	name := templateExportName
	if name == "" {
		name = sandboxName + "-template"
		if strings.HasPrefix(name, "cloma-") {
			name = strings.TrimPrefix(name, "cloma-")
			if !strings.HasSuffix(name, "-template") {
				name += "-template"
			}
		}
	}
	dest, err := clomatemplate.RegistryPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dest); err == nil && !templateExportForce {
		return fmt.Errorf("template %q already exists at %s (use --force to overwrite)", name, dest)
	}

	fmt.Printf("Exporting from %s (agent %s): %s\n", sandboxName, agent, strings.Join(paths, ", "))

	// Build the file list inside the sandbox so missing paths are skipped,
	// then stream one tar archive to the host. bash is used for the array;
	// the start script already requires it.
	script := `set -euo pipefail
cd "$HOME"
items=()
for p in "$@"; do
  case "$p" in
    \~/*) p="${p#\~/}" ;;
    /home/agent/*) p="${p#/home/agent/}" ;;
    /home/agent) p="." ;;
    /*) echo "export path must be under /home/agent: $p" >&2; exit 2 ;;
  esac
  if [ -e "$p" ]; then
    items+=("$p")
  fi
done
if [ ${#items[@]} -eq 0 ]; then
  echo "no exportable paths found" >&2
  exit 1
fi
exec tar -czf - -- "${items[@]}"`

	argv := append([]string{"bash", "-c", script, "bash"}, paths...)
	data, err := sandbox.ExecCapture(sandboxName, "agent", argv...)
	if err != nil {
		return fmt.Errorf("failed to read template from sandbox: %w", err)
	}

	tmp, err := os.MkdirTemp("", "cloma-export-*")
	if err != nil {
		return fmt.Errorf("failed to create temporary directory: %w", err)
	}
	defer os.RemoveAll(tmp)

	written, skipped, err := clomatemplate.ExtractTarGz(
		bytes.NewReader(data),
		tmp,
		clomatemplate.ExtractOptions{DenySecrets: !templateExportSecrets},
	)
	if err != nil {
		return fmt.Errorf("failed to unpack export: %w", err)
	}
	if len(written) == 0 {
		return fmt.Errorf("export produced no files (all paths were missing or filtered as secrets)")
	}

	// Write a manifest when the export has none, so the template records
	// which agent it was captured from.
	manifestPath := filepath.Join(tmp, clomatemplate.ManifestFile)
	if _, statErr := os.Stat(manifestPath); os.IsNotExist(statErr) {
		manifest := fmt.Sprintf("name: %s\ndescription: \"Exported from %s\"\nagents: [%s]\n", name, sandboxName, agent)
		if err := os.WriteFile(manifestPath, []byte(manifest), 0644); err != nil {
			return fmt.Errorf("failed to write manifest: %w", err)
		}
	}

	if err := installTemplateDir(tmp, dest, templateExportForce); err != nil {
		if errors.Is(err, errTemplateExists) {
			return fmt.Errorf("template %q already exists at %s (use --force to overwrite)", name, dest)
		}
		return err
	}

	exported, err := clomatemplate.Resolve(name)
	if err != nil {
		return fmt.Errorf("exported template is invalid: %w", err)
	}
	fmt.Printf("Exported template %q to %s\n", exported.Name, dest)
	fmt.Printf("Hash: %s\n", exported.Hash)
	fmt.Printf("Files (%d):\n", len(written))
	for _, f := range written {
		fmt.Printf("  %s\n", f)
	}
	if len(skipped) > 0 {
		fmt.Printf("Skipped %d credential/cache path(s):\n", len(skipped))
		for _, f := range skipped {
			fmt.Printf("  %s\n", f)
		}
	}
	if templateExportSecrets {
		fmt.Fprintln(os.Stderr, "WARNING: --include-secrets was used; review the exported files before sharing this template.")
	}
	return nil
}

func runTemplateApply(cmd *cobra.Command, args []string) error {
	sandboxName := args[0]

	exists, err := sandbox.Exists(sandboxName)
	if err != nil {
		return fmt.Errorf("failed to check sandbox: %w", err)
	}
	if !exists {
		return fmt.Errorf("sandbox does not exist: %s", sandboxName)
	}

	agent, _ := sandbox.GetStoredAgent(sandboxName)
	agent = sandbox.NormalizeAgent(agent)

	t, err := resolveTemplate(args[1], agent)
	if err != nil {
		return err
	}
	defer t.Cleanup()

	stagedTemplateDir, err := sandbox.StageTemplate(sandboxName, t)
	if err != nil {
		return err
	}
	if err := sandbox.ApplyStagedTemplate(sandboxName, stagedTemplateDir); err != nil {
		return fmt.Errorf("failed to apply template: %w", err)
	}

	info := &sandbox.TemplateInfo{
		Name:      t.Name,
		Source:    t.Source,
		Hash:      t.Hash,
		AppliedAt: time.Now(),
	}
	if err := sandbox.StoreTemplate(sandboxName, info); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not record template: %v\n", err)
	}
	fmt.Printf("Applied template %q (%s) to sandbox %s\n", t.Name, shortHash(t.Hash), sandboxName)
	return nil
}

// errTemplateExists reports that installTemplateDir refused to replace an
// existing template.
var errTemplateExists = errors.New("template already exists")

// installTemplateDir copies a template tree into the registry. It stages the
// copy in a temporary sibling and renames it into place, so a failed copy
// never destroys an existing template, even with force.
func installTemplateDir(srcRoot, dest string, force bool) error {
	if _, err := os.Stat(dest); err == nil {
		if !force {
			return fmt.Errorf("%w: %s", errTemplateExists, dest)
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return fmt.Errorf("failed to create template directory: %w", err)
	}
	tmp, err := os.MkdirTemp(parent, ".cloma-import-*")
	if err != nil {
		return fmt.Errorf("failed to create temporary directory: %w", err)
	}
	defer os.RemoveAll(tmp)

	if err := clomatemplate.CopyDir(srcRoot, tmp); err != nil {
		return fmt.Errorf("failed to copy template: %w", err)
	}
	if err := os.Chmod(tmp, 0755); err != nil {
		return fmt.Errorf("failed to set template permissions: %w", err)
	}
	if force {
		if err := os.RemoveAll(dest); err != nil {
			return fmt.Errorf("failed to replace existing template: %w", err)
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		return fmt.Errorf("failed to install template: %w", err)
	}
	return nil
}

func runTemplateRemove(cmd *cobra.Command, args []string) error {
	name := args[0]
	dir, err := clomatemplate.RegistryPath(name)
	if err != nil {
		return err
	}
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("template %q not found in %s", name, clomatemplate.TemplatesDir())
		}
		return err
	}
	if !templateRemoveForce {
		return fmt.Errorf("refusing to remove %q without --force", name)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("failed to remove template: %w", err)
	}
	fmt.Printf("Removed template %q\n", name)
	return nil
}
