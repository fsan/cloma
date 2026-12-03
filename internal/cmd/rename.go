package cmd

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/netmon"
	"github.com/fsan/cloma/internal/sandbox"
	clomatemplate "github.com/fsan/cloma/internal/template"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var (
	renameForce   bool
	renameName    string
	renameRebuild bool
)

// renameCmd represents the rename command.
var renameCmd = &cobra.Command{
	Use:     "rename <old> <new>",
	Aliases: []string{"mv"},
	Short:   "Rename an existing sandbox",
	Long: `Rename an existing cloma-managed sandbox.

Both names are treated as labels: cloma slugifies them and ensures the
"cloma-" prefix, so a label ("work") and a full name copied from
` + "`cloma list`" + ` ("cloma-work") are both accepted.

Pass both names positionally, or use --name for the current sandbox and give
only the new name as the argument:

  cloma rename old new
  cloma rename --name old new

The Docker Sandboxes CLI has no rename operation: a sandbox's name is fixed
when it is created. cloma therefore recreates the sandbox under the new name.

On the sbx backend the default preserves the sandbox filesystem: cloma stops
the old sandbox, snapshots it with ` + "`sbx template save`" + `, creates the replacement
from that snapshot, and removes the temporary snapshot and the old sandbox.
Installed packages and files inside the sandbox are carried over. Host
workspace mounts are excluded from the snapshot but are remounted by path;
agent configuration is regenerated at launch, and cloma's recorded template
layer is staged again. Everything cloma records (agent, creation time, network
policy, template, published ports) is carried over and re-applied.

Use --rebuild to skip the snapshot and recreate the sandbox from scratch. This
is faster, but files stored only inside the sandbox (installed packages beyond
what provisioning installs, shell history, agent session state kept outside the
workspace) are lost. --rebuild is required on the legacy ` + "`docker sandbox`" + ` backend,
which has no snapshot primitive.

A running sandbox is stopped first; running agent/shell sessions end and are
not restarted. The replacement keeps the old sandbox's run state (running
stays running, stopped stays stopped). An active ` + "`cloma net capture`" + ` on the
sandbox is refused: stop the capture first so its pcap is saved. Pass --force
to skip the confirmation prompt.

Examples:
  cloma rename cloma-old work
  cloma rename --name cloma-old work
  cloma rename cloma-myproject-a1b2c3d4 cloma-work
  cloma rename old new --force
  cloma rename old new --rebuild          # discard in-sandbox files
  cloma rename old new --json`,
	Args:         cobra.RangeArgs(1, 2),
	SilenceUsage: true,
	RunE:         runRename,
}

func init() {
	rootCmd.AddCommand(renameCmd)
	renameCmd.Flags().BoolVarP(&renameForce, "force", "f", false, "Rename without the confirmation prompt")
	renameCmd.Flags().StringVarP(&renameName, "name", "n", "", "Current sandbox name; use instead of the first positional argument")
	renameCmd.Flags().BoolVar(&renameRebuild, "rebuild", false, "Recreate the sandbox from scratch instead of preserving its filesystem (in-sandbox files are lost)")
}

func runRename(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	// Accept both `rename <old> <new>` and `rename --name <old> <new>`.
	var oldArg, newArg string
	switch {
	case renameName != "" && len(args) == 1:
		oldArg, newArg = renameName, args[0]
	case renameName == "" && len(args) == 2:
		oldArg, newArg = args[0], args[1]
	case renameName != "" && len(args) == 2:
		return fmt.Errorf("specify the current sandbox either with --name or as the first argument, not both")
	default:
		return fmt.Errorf("usage: cloma rename <old> <new> (or cloma rename --name <old> <new>)")
	}

	oldName, err := workspace.ResolveSandboxName(oldArg)
	if err != nil {
		return fmt.Errorf("invalid sandbox name %q: %w", oldArg, err)
	}
	newName, err := workspace.ResolveSandboxName(newArg)
	if err != nil {
		return fmt.Errorf("invalid new sandbox name %q: %w", newArg, err)
	}
	if oldName == newName {
		return fmt.Errorf("sandbox is already named %s", oldName)
	}

	if err := sandbox.EnsureSandboxCLI(); err != nil {
		return fmt.Errorf("sandbox CLI required: %w\nHint: Install Docker Sandboxes (sbx) from https://docs.docker.com/ai/sandboxes/", err)
	}

	preserveData := !renameRebuild
	if preserveData && !sandbox.DetectBackend().IsSBX() {
		return fmt.Errorf("the legacy `docker sandbox` backend cannot preserve a sandbox's filesystem during a rename; re-run with --rebuild to recreate it (in-sandbox files will be lost)")
	}

	// Validate both names and gather details for the confirmation prompt.
	listed, err := sandbox.List()
	if err != nil {
		return fmt.Errorf("failed to list sandboxes: %w", err)
	}
	found := false
	wasRunning := false
	for _, sb := range listed {
		if sb.Name == newName {
			return fmt.Errorf("a sandbox named %s already exists; choose another name", newName)
		}
		if sb.Name == oldName {
			found = true
			wasRunning = sb.Status == "running" || sb.State == "running"
		}
	}
	if !found {
		return fmt.Errorf("sandbox does not exist: %s", oldName)
	}

	meta, err := sandbox.GetMetadata(oldName)
	if err != nil {
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", oldName, err)
	}
	if strings.TrimSpace(meta.Workspace) == "" {
		return fmt.Errorf("sandbox %s has no cloma workspace record; it cannot be recreated under a new name (create it with `cloma run`)", oldName)
	}
	agent := sandbox.NormalizeAgent(meta.Agent)

	// An active capture records the sandbox name and streams a pcap out of
	// that microVM. Renaming (which rebuilds it) would strand the capture, so
	// refuse until it is stopped and its pcap is safely downloaded.
	if active := activeCapturesFor(oldName); len(active) > 0 {
		return fmt.Errorf("sandbox %s has an active packet capture (%s); stop it first with `cloma net capture stop <id>` so its pcap is saved",
			oldName, strings.Join(active, ", "))
	}

	if !renameForce {
		// Keep stdout valid JSON when --json is used: prompt on stderr.
		promptOut := io.Writer(os.Stdout)
		abortOut := io.Writer(os.Stdout)
		if jsonOutput {
			promptOut = os.Stderr
			abortOut = os.Stderr
		}
		if !confirmRename(promptOut, oldName, newName, meta.Workspace, agent, wasRunning, preserveData) {
			fmt.Fprintln(abortOut, "Aborted.")
			return nil
		}
	}

	// Resolve the recorded template so the replacement is immediately usable.
	// A template that can no longer be resolved is a non-fatal warning: the
	// record is kept and a later `cloma run` will try again.
	var tpl *clomatemplate.Template
	templateWarning := ""
	if meta.Template != nil {
		var lastErr error
		for _, spec := range []string{meta.Template.Source, meta.Template.Name} {
			if spec == "" {
				continue
			}
			t, resolveErr := resolveTemplate(spec, agent)
			if resolveErr == nil {
				tpl = t
				defer tpl.Cleanup()
				break
			}
			lastErr = resolveErr
		}
		if tpl == nil {
			if lastErr == nil {
				lastErr = clomatemplate.ErrNotFound
			}
			templateWarning = fmt.Sprintf("previously applied template %q is no longer available (%v); the replacement will not stage it", meta.Template.Name, lastErr)
			// In JSON mode the warning is carried in the result instead, so
			// stdout stays a single JSON document.
			if !jsonOutput {
				fmt.Fprintf(os.Stderr, "Warning: %s\n", templateWarning)
			}
		}
	}

	if !jsonOutput {
		fmt.Printf("Renaming sandbox: %s -> %s\n", oldName, newName)
		fmt.Printf("Workspace: %s\n", meta.Workspace)
		fmt.Printf("Agent: %s\n", agent)
		if preserveData {
			fmt.Println("Snapshotting the sandbox filesystem and recreating it under the new name (this can take a while)...")
		} else {
			fmt.Println("Rebuilding the sandbox from scratch under the new name (this can take a while)...")
		}
	}

	result, renameErr := sandbox.Rename(oldName, newName, sandbox.RenameOptions{
		OllamaPort:  config.GetOllamaPort(),
		TemplateTag: config.GetTemplateTag(),
		Template:    tpl,
		Rebuild:     renameRebuild,
	})

	if jsonOutput {
		if result != nil && templateWarning != "" {
			result.Warnings = append([]string{templateWarning}, result.Warnings...)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if result != nil {
			if err := enc.Encode(result); err != nil {
				return err
			}
		}
	} else if result != nil {
		fmt.Printf("Renamed sandbox: %s -> %s\n", result.OldName, result.NewName)
		if result.DataPreserved {
			fmt.Println("Sandbox filesystem preserved.")
		} else {
			fmt.Println("Sandbox rebuilt; in-sandbox files were not preserved.")
		}
		for _, warning := range result.Warnings {
			fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
		}
	}

	if renameErr != nil {
		return renameErr
	}
	if result == nil {
		return fmt.Errorf("rename did not produce a result")
	}

	// A path-derived sandbox name no longer matches the workspace after a
	// rename. The other workspace-driven commands already consult the registry
	// for a named sandbox from the same folder; this note makes the reliable
	// way to target the renamed sandbox explicit.
	if !jsonOutput {
		if derived := workspace.SandboxName(result.Workspace); derived != newName {
			fmt.Printf("Tip: target the renamed sandbox with `cloma run --name %s` (or `cloma shell --name %s`).\n", newName, newName)
		}
	}
	return nil
}

// confirmRename prints what a rename will do and asks for confirmation. It
// writes to out so callers using --json can send the prompt to stderr and keep
// stdout machine-readable.
func confirmRename(out io.Writer, oldName, newName, ws, agent string, running, preserveData bool) bool {
	fmt.Fprintf(out, "This will rename sandbox: %s -> %s\n", oldName, newName)
	fmt.Fprintf(out, "Workspace: %s\n", ws)
	fmt.Fprintf(out, "Agent: %s\n", agent)
	if running {
		fmt.Fprintln(out, "The sandbox is running and will be stopped first.")
	}
	if preserveData {
		fmt.Fprintln(out, "cloma cannot rename a sandbox in place, so it will snapshot its filesystem,")
		fmt.Fprintln(out, "create the new sandbox from that snapshot, and remove the old one.")
		fmt.Fprintln(out, "Installed packages and sandbox files are preserved; host workspaces are")
		fmt.Fprintln(out, "remounted by path and agent configuration is regenerated at launch.")
	} else {
		fmt.Fprintln(out, "cloma will rebuild the sandbox from scratch because the sandbox CLI")
		fmt.Fprintln(out, "cannot rename it in place. The host workspace is preserved, but files")
		fmt.Fprintln(out, "stored only inside the sandbox (installed packages, shell history, agent")
		fmt.Fprintln(out, "session state) will be lost.")
	}
	fmt.Fprint(out, "Continue? [y/N] ")

	reader := bufio.NewReader(os.Stdin)
	response, err := reader.ReadString('\n')
	if err != nil && response == "" {
		return false
	}
	response = strings.TrimSpace(strings.ToLower(response))
	return response == "y" || response == "yes"
}

// activeCapturesFor returns the ids of running captures attached to a sandbox.
func activeCapturesFor(sandboxName string) []string {
	captures, err := netmon.NewCaptureManager().List()
	if err != nil {
		// A missing/unreadable capture directory must not block a rename; the
		// failure to inspect captures is reported by the net commands.
		return nil
	}
	var ids []string
	for _, capture := range captures {
		if capture.Sandbox == sandboxName && capture.Running() {
			ids = append(ids, capture.ID)
		}
	}
	return ids
}
