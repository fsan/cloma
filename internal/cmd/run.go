package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/ollama"
	"github.com/fsan/cloma/internal/sandbox"
	clomatemplate "github.com/fsan/cloma/internal/template"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var (
	runWorkspace     string
	runModel         string
	runPort          int
	runFlags         string
	runAgent         string
	runName          string
	runEnv           []string
	runNetworkPolicy string
	runTempfs        bool
	runTempfsSize    string
	runTempfsMounted bool // set during run when --tempfs produced a real tmpfs mount
	runInteractive   bool
	runTemplate      string
	runNoTemplate    bool
)

// runCmd represents the run command
var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Run an agent in a sandbox",
	Long: `Run an agent in an isolated sandbox.

This command will:
  1. Resolve the workspace path
  2. Check prerequisites (Ollama, model, sandbox CLI)
  3. Create or resume the sandbox
  4. Stage and apply the template layer, if one is configured
  5. Configure network proxy for host access
  6. Launch the agent interactively

Passing --name resumes an existing sandbox: when a flag is omitted, its
recorded workspace, agent, model, Ollama port and extra agent flags are
reused, so "cloma run --name work" works from any directory. Environment
variables are not recorded (they often contain secrets); pass --env again.

The sandbox is isolated from your host system but has access to the
specified workspace directory and can connect to Ollama running on the host.`,
	RunE: runRun,
}

func init() {
	rootCmd.AddCommand(runCmd)

	// Register the run flags on both the `run` subcommand and the root command.
	// They share the same backing variables, so `cloma run --agent grok` and
	// `cloma --agent grok` (no subcommand) behave identically. The root command
	// defaults to running an agent, matching the documented quick-start form.
	addRunFlags(runCmd)
	addRunFlags(rootCmd)
	rootCmd.RunE = runRun

	viper.BindPFlag("model", runCmd.Flags().Lookup("model"))
	viper.BindPFlag("agent", runCmd.Flags().Lookup("agent"))
}

// addRunFlags binds the run command's flags to the shared package variables
// on the given command. Safe to call on multiple commands because each
// command owns an independent flag set.
func addRunFlags(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&runWorkspace, "workspace", "w", "", "Workspace directory (default: current directory)")
	cmd.Flags().StringVarP(&runModel, "model", "m", "", "AI model to use (default: glm-5:cloud)")
	cmd.Flags().IntVarP(&runPort, "port", "p", 0, "Ollama port (default: 11434)")
	cmd.Flags().StringVarP(&runFlags, "flags", "f", "", "Additional flags to pass to the agent")
	cmd.Flags().StringVar(&runAgent, "agent", "", "Code agent to run: claude (default), grok (Grok Build), kimi (Kimi Code), openclaw (OpenClaw), junie (Junie CLI), pi (Pi coding agent) or dsh (DeepSeek Harness)")
	cmd.Flags().StringVarP(&runName, "name", "n", "", "Name this cloma instance (overrides the workspace-derived sandbox name, enabling multiple instances from the same folder)")
	// --env can be repeated to inject multiple environment variables into the
	// sandbox. Each value must be in KEY=VALUE form, e.g. --env 'DEBUG=1'.
	cmd.Flags().StringArrayVarP(&runEnv, "env", "e", nil, "Environment variable to set in the sandbox (KEY=VALUE); repeatable")
	// --network-policy points at a YAML file declaring which host ports and
	// external domains the sandbox may reach, and which to block. Host ports
	// are reachable as host.docker.internal:<port> once allowed; by default
	// only the Ollama port is allowed.
	cmd.Flags().StringVarP(&runNetworkPolicy, "network-policy", "N", "", "Path to a YAML file with the sandbox network policy (allow/block host ports and domains)")
	// --tempfs replaces the local directory with an ephemeral workspace so the
	// sandbox never touches the real filesystem. On Linux (with root or
	// passwordless sudo) it mounts a real in-memory tmpfs; on macOS or without
	// privileges it falls back to a plain empty directory under /tmp.
	cmd.Flags().BoolVar(&runTempfs, "tempfs", false, "Use an ephemeral in-memory (tmpfs) workspace on the host instead of the local directory (falls back to a /tmp dir on macOS)")
	cmd.Flags().StringVar(&runTempfsSize, "tempfs-size", "1g", "Size of the tmpfs workspace (e.g. 1g, 512m); used with --tempfs on Linux")
	// --interactive turns the launch into a wizard: required parameters
	// (workspace, Ollama port, model, agent) are prompted one at a time, then
	// the optional ones. Flags already passed act as prompt defaults.
	cmd.Flags().BoolVarP(&runInteractive, "interactive", "i", false, "Fill in options interactively: prompt for required parameters (workspace, port, model, agent), then optional ones")
	// --template adds a user template layer. It is applied on top of the agent
	// home on every launch, after the agent's generated configuration is
	// written, so template files win. The spec is a registry name
	// (~/.cloma/templates/<name>), a directory, or a .zip.
	cmd.Flags().StringVarP(&runTemplate, "template", "t", "", "Template layer to apply: a name in ~/.cloma/templates, a directory, or a .zip")
	// --no-template disables the template recorded on an existing sandbox.
	cmd.Flags().BoolVar(&runNoTemplate, "no-template", false, "Do not apply a template, even if one was recorded for this sandbox")
}

func runRun(cmd *cobra.Command, args []string) error {
	// Initialize config
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	// Interactive mode: fill in the run options via prompts (required
	// parameters first, then optional ones) before resolving anything.
	// Flags already passed (e.g. `cloma -m <model> -i`) serve as defaults.
	if runInteractive {
		if err := interactiveSetup(); err != nil {
			return err
		}
	}

	// Validate user-supplied --env entries before doing any work so a
	// malformed value fails fast instead of after sandbox provisioning.
	for _, e := range runEnv {
		if !isValidEnvAssignment(e) {
			return fmt.Errorf("invalid --env value %q: expected KEY=VALUE form (e.g. --env 'DEBUG=1')", e)
		}
	}

	// Load the network policy, if given, before creating anything so a
	// malformed file fails fast instead of after sandbox provisioning.
	var networkPolicy *sandbox.NetworkPolicy
	if runNetworkPolicy != "" {
		p, err := sandbox.LoadNetworkPolicy(runNetworkPolicy)
		if err != nil {
			return fmt.Errorf("--network-policy: %w", err)
		}
		networkPolicy = p
	}

	// Resolve the workspace and sandbox name. With --tempfs the workspace is
	// an in-memory (tmpfs) mount on the host instead of a local directory; the
	// sandbox name must be known first so the mount point can be named after
	// it. Otherwise --name is resolved first so an existing sandbox resumes
	// with its recorded workspace, not the caller's current directory.
	var resolvedWorkspace string
	var sandboxName string
	var namedSandboxExists bool
	var err error
	if runTempfs {
		if runName != "" {
			sandboxName, err = workspace.ResolveSandboxName(runName)
			if err != nil {
				return fmt.Errorf("invalid sandbox name %q: %w", runName, err)
			}
		} else {
			sandboxName, err = workspace.RandomSandboxName()
			if err != nil {
				return fmt.Errorf("failed to generate sandbox name: %w", err)
			}
		}
		var isTmpfsMount bool
		resolvedWorkspace, isTmpfsMount, err = workspace.CreateTmpfs(sandboxName, runTempfsSize)
		if err != nil {
			return fmt.Errorf("failed to create tmpfs workspace: %w", err)
		}
		// Stash whether we got a real tmpfs mount so the display line below
		// can distinguish it from the /tmp fallback used on macOS.
		runTempfsMounted = isTmpfsMount
	} else if runName != "" {
		sandboxName, resolvedWorkspace, namedSandboxExists, err = resolveNamedRunTarget(runName, runWorkspace)
		if err != nil {
			return err
		}
	} else {
		// No --name: an explicit workspace is resolved as-is; an empty one
		// creates a random scratch workspace.
		resolvedWorkspace, err = workspace.Resolve(runWorkspace)
		if err != nil {
			return fmt.Errorf("failed to resolve workspace: %w\nHint: Ensure the path exists: %s", err, runWorkspace)
		}
		sandboxName = workspace.SandboxName(resolvedWorkspace)
		// If the path-derived name has no cloma record, use a sandbox created
		// from this workspace under another name (for example one renamed with
		// `cloma rename`, or created with --name). This mirrors how
		// `cloma shell`, `stop` and `clean` resolve a workspace.
		if stored, _ := sandbox.GetStoredWorkspace(sandboxName); stored == "" {
			if found, _ := sandbox.FindUniqueByWorkspace(resolvedWorkspace); found != "" {
				sandboxName = found
			}
		}
	}

	// Explain the common "why did it create a new sandbox?" case: --name points
	// at a name that does not exist, while another sandbox already uses this
	// workspace.
	if runName != "" && !runTempfs && !namedSandboxExists {
		if found, _ := sandbox.FindUniqueByWorkspace(resolvedWorkspace); found != "" && found != sandboxName {
			fmt.Fprintf(os.Stderr, "Warning: no sandbox named %s; found %s for this workspace. To resume it, run `cloma run --name %s`.\n", sandboxName, found, found)
		}
	}

	// Reuse the launch parameters recorded for an existing sandbox when the
	// corresponding flag is omitted. Explicit flags win; config values are the
	// fallback for sandboxes created before parameters were recorded. Env vars
	// are intentionally not recorded (they often hold secrets) and must be
	// passed again explicitly.
	storedCfg, err := sandbox.GetRunConfig(sandboxName)
	if err != nil {
		return fmt.Errorf("failed to read recorded launch parameters for %s: %w", sandboxName, err)
	}

	model := storedCfg.Model
	if model == "" {
		model = config.GetModel()
	}
	if runModel != "" {
		model = runModel
	}

	ollamaPort := storedCfg.OllamaPort
	if ollamaPort == 0 {
		ollamaPort = config.GetOllamaPort()
	}
	if runPort != 0 {
		ollamaPort = runPort
	}

	ollamaURL := fmt.Sprintf("http://localhost:%d", ollamaPort)

	// Resolve the code agent (claude by default, grok for Grok Build, kimi for
	// Kimi Code, openclaw for OpenClaw, junie for Junie CLI, pi for the Pi
	// coding agent, dsh for DeepSeek Harness). A recorded agent wins over the
	// config default so `cloma run --name <sandbox>` resumes the same agent.
	agent := storedCfg.Agent
	if agent == "" {
		agent = config.GetAgent()
	}
	if runAgent != "" {
		agent = runAgent
	}
	agent = sandbox.NormalizeAgent(agent)

	// --flags "" is a meaningful explicit choice (clear recorded flags), so it
	// is detected with Changed rather than a non-empty check. The interactive
	// wizard also counts as explicit.
	launchFlags := storedCfg.Flags
	if runInteractive || cmd.Flags().Changed("flags") {
		launchFlags = runFlags
	}

	// Resolve an explicitly requested template using the final agent. An
	// existing sandbox's recorded template is carried forward below.
	var tpl *clomatemplate.Template
	if !runNoTemplate {
		templateSpec := runTemplate
		if templateSpec == "" {
			templateSpec = config.GetTemplate()
		}
		if templateSpec != "" {
			t, err := resolveTemplate(templateSpec, agent)
			if err != nil {
				return fmt.Errorf("--template: %w", err)
			}
			tpl = t
			defer tpl.Cleanup()
		}
	}

	// Carry forward the template recorded for an existing sandbox when this
	// run names none. Read it before Create: a workspace change makes Create
	// rebuild the sandbox, which drops the recorded metadata.
	if tpl == nil && !runNoTemplate && runTemplate == "" && config.GetTemplate() == "" {
		if stored, err := sandbox.GetStoredTemplate(sandboxName); err == nil && stored != nil {
			// Prefer the original source (which may be a directory or zip).
			// Fall back to the registry name in case the source moved but the
			// template was imported under the same name.
			var lastErr error
			for _, spec := range []string{stored.Source, stored.Name} {
				if spec == "" {
					continue
				}
				if t, err := resolveTemplate(spec, agent); err == nil {
					tpl = t
					defer tpl.Cleanup()
					break
				} else {
					lastErr = err
				}
			}
			if tpl == nil {
				if lastErr == nil {
					lastErr = clomatemplate.ErrNotFound
				}
				fmt.Fprintf(os.Stderr, "Warning: previously applied template %q is no longer available (%v); launching without it\n", stored.Name, lastErr)
			}
		}
	}

	// Carry forward the network policy recorded for an existing sandbox when
	// this run names none. This is what lets `cloma policy set` change a
	// sandbox's policy for subsequent launches, and what keeps an explicitly
	// recorded block list from silently disappearing on the next run.
	if networkPolicy == nil && runNetworkPolicy == "" {
		if stored, err := sandbox.GetStoredNetworkPolicy(sandboxName); err == nil && stored != nil {
			networkPolicy = stored
		}
	}

	// Display configuration
	if verbose > 0 {
		fmt.Println("=== Launching Agent in Sandbox ===")
		fmt.Println()
	}
	fmt.Printf("Model: %s\n", model)
	fmt.Printf("Agent: %s\n", agent)
	fmt.Printf("Ollama: http://host.docker.internal:%d\n", ollamaPort)
	if runTempfs {
		if runTempfsMounted {
			fmt.Printf("Workspace: %s (tmpfs, %s)\n", resolvedWorkspace, runTempfsSize)
		} else {
			// Fallback: a plain empty directory under /tmp (e.g. on macOS,
			// where a kernel tmpfs mount is not available).
			fmt.Printf("Workspace: %s (temp dir)\n", resolvedWorkspace)
		}
	} else {
		fmt.Printf("Workspace: %s\n", resolvedWorkspace)
	}
	fmt.Printf("Sandbox: %s\n", sandboxName)
	if tpl != nil {
		fmt.Printf("Template: %s (%s)\n", tpl.Name, shortHash(tpl.Hash))
	} else if runNoTemplate {
		fmt.Printf("Template: none (--no-template)\n")
	}
	if launchFlags != "" {
		fmt.Printf("Flags: %s\n", launchFlags)
	}
	if len(runEnv) > 0 {
		fmt.Printf("Env: %s\n", strings.Join(runEnv, " "))
	}
	fmt.Println()

	// Check prerequisites
	if verbose > 0 {
		fmt.Println("Checking prerequisites...")
	}

	// Check the sandbox CLI (standalone sbx, or the legacy docker sandbox
	// plugin on older Docker Desktop installs).
	if err := sandbox.EnsureSandboxCLI(); err != nil {
		return fmt.Errorf("sandbox CLI required: %w\nHint: Install Docker Sandboxes (sbx) from https://docs.docker.com/ai/sandboxes/", err)
	}

	// Create Ollama client and check availability
	ollamaClient := ollama.NewClient(ollamaURL)
	if err := ollamaClient.WaitForAvailable(20); err != nil {
		return err
	}

	// Ensure model exists
	if err := ollamaClient.EnsureModel(model); err != nil {
		return err
	}

	// Create sandbox client
	sandboxClient := sandbox.NewClient(
		sandbox.WithTemplateTag(config.GetTemplateTag()),
		sandbox.WithAgent(agent),
		sandbox.WithOllamaPort(ollamaPort),
	)

	// Ensure sandbox exists
	if verbose > 0 {
		fmt.Println("Ensuring sandbox exists...")
	}
	if err := sandboxClient.Create(sandboxName, resolvedWorkspace); err != nil {
		return fmt.Errorf("failed to create sandbox: %w", err)
	}
	// Record this launch for the idle-time sort and stale-sandbox prompt. The
	// registry entry may already exist (reuse), in which case Create returns
	// without touching it.
	if err := sandbox.TouchSandbox(sandboxName); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not record last-used time: %v\n", err)
	}
	// Record the effective launch parameters so a later `cloma run --name`
	// resumes with the same agent, model, port and flags without repeating
	// them. Env vars are not recorded because they often contain secrets.
	if err := sandbox.StoreRunConfig(sandboxName, sandbox.RunConfig{
		Model:      model,
		Agent:      agent,
		OllamaPort: ollamaPort,
		Flags:      launchFlags,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not record launch parameters: %v\n", err)
	}

	// Stage the template payload in the sandbox before launching. Staging
	// uses exec, which also wakes a stopped sandbox; the launch exec would do
	// that anyway. The payload is replaced on every run so edits to the
	// template on the host take effect, and so template files keep winning
	// over generated configuration.
	var stagedTemplateDir string
	if tpl != nil {
		stagedTemplateDir, err = sandbox.StageTemplate(sandboxName, tpl)
		if err != nil {
			return err
		}
		info := &sandbox.TemplateInfo{
			Name:      tpl.Name,
			Source:    tpl.Source,
			Hash:      tpl.Hash,
			AppliedAt: time.Now(),
		}
		if err := sandbox.StoreTemplate(sandboxName, info); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not record template: %v\n", err)
		}
	} else if stored, _ := sandbox.GetStoredTemplate(sandboxName); stored != nil {
		// No template this launch: clear the record and the staged payload so
		// a later launch cannot apply one the user did not ask for.
		if err := sandbox.ClearStagedTemplate(sandboxName); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not clear staged template: %v\n", err)
		}
		if err := sandbox.StoreTemplate(sandboxName, nil); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not clear recorded template: %v\n", err)
		}
	}

	// Check if sandbox is running
	isRunning, err := sandbox.IsRunning(sandboxName)
	if err != nil {
		return fmt.Errorf("failed to check sandbox status: %w", err)
	}

	if verbose > 0 {
		if isRunning {
			fmt.Printf("Sandbox is running: %s\n", sandboxName)
		} else {
			fmt.Printf("Sandbox exists but not running, will be started on exec: %s\n", sandboxName)
		}
	}

	// Configure network proxy for host access. Without --network-policy
	// this allows just the Ollama port, as before; with it, the policy
	// file's allow/block entries are applied (block wins over allow).
	if verbose > 0 {
		fmt.Printf("Configuring network policy...\n")
	}
	if networkPolicy != nil {
		fmt.Printf("Network policy: %s\n", networkPolicy.Summary())
	}
	for _, warning := range sandboxClient.ApplyNetworkPolicy(sandboxName, networkPolicy, ollamaPort) {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}
	// Record the effective policy in the registry so `cloma list` and the
	// menu bar app can show what the sandbox may reach. A nil policy still
	// records the default (Ollama port only).
	if err := sandbox.StoreNetworkPolicy(sandboxName, networkPolicy.Effective(ollamaPort)); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not record network policy: %v\n", err)
	}

	// Launch agent
	fmt.Println("Launching agent...")
	fmt.Println()

	// Build environment variables for the start script.
	// The script reads these generic CLOMA_* values for all agents and
	// derives agent-specific configuration (e.g. ANTHROPIC_* for Claude Code,
	// ~/.grok/config.toml for Grok Build, ~/.kimi-code/config.toml for Kimi
	// Code) from them.
	sandboxOllamaURL := fmt.Sprintf("http://host.docker.internal:%d", ollamaPort)
	envVars := []string{
		fmt.Sprintf("CLOMA_AGENT=%s", agent),
		fmt.Sprintf("CLOMA_MODEL=%s", model),
		fmt.Sprintf("CLOMA_OLLAMA_URL=%s", sandboxOllamaURL),
	}
	if tpl != nil {
		// start-agent.sh overlays this staged payload onto $HOME immediately
		// before starting the agent, after generated config is written.
		envVars = append(envVars,
			fmt.Sprintf("CLOMA_TEMPLATE_DIR=%s", stagedTemplateDir),
			fmt.Sprintf("CLOMA_TEMPLATE_NAME=%s", tpl.Name),
		)
	}
	// Claude Code also consumes the Anthropic-style variables directly; keep
	// passing them so the default agent behaves exactly as before.
	if agent == sandbox.AgentClaude {
		envVars = append(envVars,
			"ANTHROPIC_AUTH_TOKEN=ollama",
			"ANTHROPIC_API_KEY=",
			fmt.Sprintf("ANTHROPIC_BASE_URL=%s", sandboxOllamaURL),
			fmt.Sprintf("CLAUDE_CODE_MODEL=%s", model),
		)
	}
	if launchFlags != "" {
		envVars = append(envVars, fmt.Sprintf("CLOMA_FLAGS=%s", launchFlags))
		// Backwards-compatible alias used by the previous Claude Code script.
		if agent == sandbox.AgentClaude {
			envVars = append(envVars, fmt.Sprintf("CLAUDE_CODE_FLAGS=%s", launchFlags))
		}
	}

	// Append user-supplied --env entries last so they can override any of the
	// cloma-managed variables above (e.g. CLOMA_MODEL) if the user wants to.
	envVars = append(envVars, runEnv...)

	// DeepSeek Harness serves a browser UI bound to the sandbox loopback
	// (127.0.0.1:3080); it refuses to bind 0.0.0.0, so it cannot be published
	// with `sbx ports`, and the deprecated `docker sandbox` backend cloma uses
	// has no port-forwarding at all. Reaching the UI from the host therefore
	// needs a tunnel that must be set up deliberately. cloma does NOT touch
	// host networking on the default path: the forward below runs only when
	// CLOMA_DSH_WEB_FORWARD=1 is set, and even then it only opens an ssh -L
	// tunnel (it never reconfigures host networking).
	if agent == sandbox.AgentDsh {
		if os.Getenv("CLOMA_DSH_WEB_FORWARD") == "1" {
			// If the standalone sbx CLI is present, make sure the managed
			// `Host *.sbx` block exists so sandbox names resolve as SSH hosts
			// (requires sbx v0.37.0+); otherwise StartSSHForward explains what
			// is missing.
			if err := sandbox.SetupSandboxSSH(); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
			}
			hostPort := sandbox.FreeLoopbackPort(sandbox.DefaultDshWebPort)
			forward, err := sandbox.StartSSHForward(sandboxName, hostPort, sandbox.DefaultDshWebPort)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: could not forward the DeepSeek Harness web UI to the host: %v\n", err)
			} else {
				defer forward.Stop()
				fmt.Printf("Web UI: http://localhost:%d (forwarded from the sandbox)\n\n", forward.HostPort)
			}
		} else {
			fmt.Printf("DeepSeek Harness web UI is listening on 127.0.0.1:%d inside the sandbox.\n", sandbox.DefaultDshWebPort)
			fmt.Printf("Reaching it from the host needs a manual tunnel (see the --agent dsh section of the README);\n")
			fmt.Printf("set CLOMA_DSH_WEB_FORWARD=1 to let cloma try an ssh -L forward automatically.\n\n")
		}
	}

	// Execute agent in sandbox
	return launchAgent(sandboxName, resolvedWorkspace, envVars)
}

// resolveNamedRunTarget resolves an explicit --name and its workspace.
//
// When --workspace is omitted, an existing sandbox resumes with the workspace
// recorded when it was created, regardless of the caller's current directory.
// This is what makes `cloma run --name <sandbox>` resume the sandbox instead of
// rebuilding it at the current folder. A new named sandbox still defaults to
// the current directory. existing reports whether a cloma registry record was
// found for the name.
func resolveNamedRunTarget(nameLabel, workspaceFlag string) (name, workspacePath string, existing bool, err error) {
	name, err = workspace.ResolveSandboxName(nameLabel)
	if err != nil {
		return "", "", false, fmt.Errorf("invalid sandbox name %q: %w", nameLabel, err)
	}

	stored, _ := sandbox.GetStoredWorkspace(name)
	if stored != "" {
		existing = true
		if workspaceFlag == "" {
			resolved, resolveErr := workspace.Resolve(stored)
			if resolveErr != nil {
				return "", "", true, fmt.Errorf("sandbox %s records workspace %s, which is not accessible: %w\nHint: pass --workspace to point it at a new location (this recreates the sandbox and discards its in-sandbox files), or remove it with `cloma clean --name %s`", name, stored, resolveErr, name)
			}
			return name, resolved, true, nil
		}
	}

	if workspaceFlag == "" {
		workspaceFlag = "."
	}
	resolved, resolveErr := workspace.Resolve(workspaceFlag)
	if resolveErr != nil {
		return "", "", existing, fmt.Errorf("failed to resolve workspace: %w\nHint: Ensure the path exists: %s", resolveErr, workspaceFlag)
	}
	return name, resolved, existing, nil
}

// isValidEnvAssignment reports whether s is a valid KEY=VALUE assignment
// suitable for passing through to the sandbox with `docker exec -e`.
// The key must be a non-empty shell-style identifier and may not contain a
// space; the value may be empty.
func isValidEnvAssignment(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq <= 0 {
		return false
	}
	key := s[:eq]
	if key == "" || strings.ContainsAny(key, " \t") {
		return false
	}
	// First character must be a letter or underscore to match shell env
	// variable naming conventions.
	c := key[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_') {
		return false
	}
	return true
}

// resolveTemplate resolves a template spec and checks that it supports the
// selected agent. The caller owns the returned template and must call Cleanup.
func resolveTemplate(spec, agent string) (*clomatemplate.Template, error) {
	t, err := clomatemplate.Resolve(spec)
	if err != nil {
		return nil, err
	}
	if !t.SupportsAgent(agent) {
		t.Cleanup()
		return nil, fmt.Errorf("template %q only supports agents %s (requested %q)", t.Name, strings.Join(t.Agents, ", "), agent)
	}
	return t, nil
}

// shortHash renders a template hash for display.
func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

func launchAgent(sandboxName, workspacePath string, envVars []string) error {
	args := []string{
		"exec",
		"-it",
		"-u", "agent",
		"-w", workspacePath,
	}

	for _, env := range envVars {
		args = append(args, "-e", env)
	}

	args = append(args, sandboxName, "/usr/local/bin/start-agent.sh")

	sandboxCmd := sandbox.Command(args...)
	sandboxCmd.Stdin = os.Stdin
	sandboxCmd.Stdout = os.Stdout
	sandboxCmd.Stderr = os.Stderr

	return sandboxCmd.Run()
}
