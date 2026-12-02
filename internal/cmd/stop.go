package cmd

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var stopWorkspace string
var stopName string
var stopAll bool

// stopCmd represents the stop command
var stopCmd = &cobra.Command{
	Use:   "stop [name...]",
	Short: "Stop one or more running sandboxes",
	Long: `Stop running Docker sandboxes.

This command stops the sandbox for the specified workspace.
The sandbox is preserved and can be restarted later with 'cloma run' or 'cloma shell'.

Use positional arguments or --name (or -n) to stop a sandbox by name, bypassing
name generation from the workspace path. Each value is treated as a label:
cloma slugifies it and ensures the "cloma-" prefix, so passing either a label
(e.g. "instance1") or a full name copied from 'cloma list' (e.g.
"cloma-instance1") works. When no name is provided, the sandbox name is
derived from the workspace directory (default: current directory).

Use --all to stop every running cloma-managed sandbox.

If the sandbox does not exist or is already stopped, this command does nothing.`,
	RunE: runStop,
}

func init() {
	rootCmd.AddCommand(stopCmd)

	stopCmd.Flags().StringVarP(&stopWorkspace, "workspace", "w", "", "Workspace directory (default: current directory)")
	stopCmd.Flags().StringVarP(&stopName, "name", "n", "", "Sandbox name (overrides name generation from workspace)")
	stopCmd.Flags().BoolVar(&stopAll, "all", false, "Stop every running cloma-managed sandbox")
}

func runStop(cmd *cobra.Command, args []string) error {
	// Initialize config
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	var names []string
	switch {
	case stopAll:
		sandboxes, err := sandbox.List()
		if err != nil {
			return fmt.Errorf("failed to list sandboxes: %w", err)
		}
		for _, sb := range sandboxes {
			if strings.HasPrefix(sb.Name, "cloma-") {
				names = append(names, sb.Name)
			}
		}
	case len(args) > 0:
		for _, arg := range args {
			name, err := workspace.ResolveSandboxName(arg)
			if err != nil {
				return fmt.Errorf("invalid sandbox name %q: %w", arg, err)
			}
			names = append(names, name)
		}
	case stopName != "":
		name, err := workspace.ResolveSandboxName(stopName)
		if err != nil {
			return fmt.Errorf("invalid sandbox name %q: %w", stopName, err)
		}
		names = append(names, name)
	default:
		// Derive sandbox name from the workspace path (default: current
		// directory), with a fallback to the registry for sandboxes created
		// with --name.
		name, _, err := resolveSandboxNameFromWorkspace(stopWorkspace)
		if err != nil {
			return err
		}
		names = append(names, name)
	}

	if len(names) == 0 {
		fmt.Println("No cloma-managed sandboxes found.")
		return nil
	}

	// Check the sandbox CLI
	if err := sandbox.EnsureSandboxCLI(); err != nil {
		return fmt.Errorf("sandbox CLI required: %w\nHint: Install Docker Sandboxes (sbx) from https://docs.docker.com/ai/sandboxes/", err)
	}

	var errs []error
	for _, name := range names {
		if err := stopSandboxByName(name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func stopSandboxByName(name string) error {
	// Check if sandbox exists
	exists, err := sandbox.Exists(name)
	if err != nil {
		return fmt.Errorf("failed to check if sandbox exists: %w", err)
	}

	if !exists {
		fmt.Printf("Sandbox does not exist: %s\n", name)
		return nil
	}

	// Check if running
	isRunning, err := sandbox.IsRunning(name)
	if err != nil {
		return fmt.Errorf("failed to check sandbox status: %w", err)
	}

	if !isRunning {
		fmt.Printf("Sandbox is not running: %s\n", name)
		return nil
	}

	// Stop the sandbox
	fmt.Printf("Stopping sandbox: %s\n", name)
	if err := sandbox.Stop(name); err != nil {
		return fmt.Errorf("failed to stop sandbox %s: %w", name, err)
	}
	if err := sandbox.TouchSandbox(name); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not record last-used time: %v\n", err)
	}

	fmt.Println("Sandbox stopped.")
	return nil
}
