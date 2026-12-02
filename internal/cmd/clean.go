package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var cleanWorkspace string
var cleanName string
var cleanForce bool

// cleanCmd represents the clean command
var cleanCmd = &cobra.Command{
	Use:   "clean [name...]",
	Short: "Remove one or more sandboxes completely",
	Long: `Remove Docker sandboxes completely.

This command stops and removes the sandbox for the specified workspace.
All data in the sandbox will be lost, but the workspace directory on the host
is preserved. Metadata, any staged template, and a --tempfs workspace are
cleaned up as well.

Use --name (or -n) or positional arguments to remove sandboxes by name,
bypassing name generation from the workspace path. The value is treated as a
label: cloma slugifies it and ensures the "cloma-" prefix, so passing either a
label (e.g. "instance1") or a full name copied from 'cloma list' (e.g.
"cloma-instance1") works. Multiple positional names are removed in sequence.
When no name is provided, the sandbox name is derived from the workspace
directory (default: current directory).

Use --force to skip the confirmation prompt.`,
	RunE: runClean,
}

func init() {
	rootCmd.AddCommand(cleanCmd)

	cleanCmd.Flags().StringVarP(&cleanWorkspace, "workspace", "w", "", "Workspace directory (default: current directory)")
	cleanCmd.Flags().StringVarP(&cleanName, "name", "n", "", "Sandbox name (overrides name generation from workspace)")
	cleanCmd.Flags().BoolVarP(&cleanForce, "force", "f", false, "Skip confirmation prompt")
}

type cleanTarget struct {
	name      string
	workspace string
}

func runClean(cmd *cobra.Command, args []string) error {
	// Initialize config
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	// Determine the sandbox names: positional arguments first, then --name,
	// otherwise derive one from the workspace path (default: current
	// directory).
	var targets []cleanTarget
	switch {
	case len(args) > 0:
		for _, arg := range args {
			name, err := workspace.ResolveSandboxName(arg)
			if err != nil {
				return fmt.Errorf("invalid sandbox name %q: %w", arg, err)
			}
			targets = append(targets, cleanTarget{name: name, workspace: "<by name>"})
		}
	case cleanName != "":
		name, err := workspace.ResolveSandboxName(cleanName)
		if err != nil {
			return fmt.Errorf("invalid sandbox name %q: %w", cleanName, err)
		}
		targets = append(targets, cleanTarget{name: name, workspace: "<by name>"})
	default:
		name, resolvedWorkspace, err := resolveSandboxNameFromWorkspace(cleanWorkspace)
		if err != nil {
			return err
		}
		targets = append(targets, cleanTarget{name: name, workspace: resolvedWorkspace})
	}

	// Check the sandbox CLI
	if err := sandbox.EnsureSandboxCLI(); err != nil {
		return fmt.Errorf("sandbox CLI required: %w\nHint: Install Docker Sandboxes (sbx) from https://docs.docker.com/ai/sandboxes/", err)
	}

	// One list call is enough to check existence and status for every target.
	listed, err := sandbox.List()
	if err != nil {
		return fmt.Errorf("failed to list sandboxes: %w", err)
	}
	live := make(map[string]sandbox.Sandbox, len(listed))
	for _, sb := range listed {
		live[sb.Name] = sb
	}

	var existing []cleanTarget
	for _, target := range targets {
		if _, ok := live[target.name]; !ok {
			fmt.Printf("Sandbox does not exist: %s\n", target.name)
			continue
		}
		existing = append(existing, target)
	}
	if len(existing) == 0 {
		return nil
	}

	// Confirm removal unless --force is set
	if !cleanForce {
		if len(existing) == 1 {
			fmt.Printf("This will remove sandbox: %s\n", existing[0].name)
			fmt.Printf("Workspace: %s\n", existing[0].workspace)
		} else {
			fmt.Printf("This will remove %d sandboxes:\n", len(existing))
			for _, target := range existing {
				fmt.Printf("  - %s\n", target.name)
			}
		}
		fmt.Println("All data in the sandboxes will be lost.")
		fmt.Print("Continue? [y/N] ")

		reader := bufio.NewReader(os.Stdin)
		response, err := reader.ReadString('\n')
		if err != nil {
			return fmt.Errorf("failed to read response: %w", err)
		}

		response = strings.TrimSpace(strings.ToLower(response))
		if response != "y" && response != "yes" {
			fmt.Println("Aborted.")
			return nil
		}
	}

	var errs []error
	for _, target := range existing {
		if err := cleanOne(target.name); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// cleanOne stops and removes a single sandbox, including its cloma metadata
// and any --tempfs workspace.
func cleanOne(name string) error {
	fmt.Printf("Removing sandbox: %s\n", name)

	// Clean stops first when needed, removes the sandbox, clears the registry
	// entry, and unmounts/removes a --tempfs workspace.
	if err := sandbox.Clean(name); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Could not remove sandbox completely: %v\n", err)
		return err
	}

	fmt.Println("Sandbox removed.")
	return nil
}
