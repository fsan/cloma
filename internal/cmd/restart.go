package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var restartAll bool

var restartCmd = &cobra.Command{
	Use:   "restart [sandbox...]",
	Short: "Restart one or more sandboxes",
	Long: `Restart sandboxes without launching an agent.

Running sandboxes are stopped and started again; stopped sandboxes are simply
started. Pass one or more sandbox names or labels, or --all to restart every
cloma-managed sandbox.

Network policy rules and published ports are preserved by the sandbox backend,
so a restart is safe for an agent session that can resume.`,
	RunE: runRestart,
}

func init() {
	rootCmd.AddCommand(restartCmd)
	restartCmd.Flags().BoolVar(&restartAll, "all", false, "Restart every cloma-managed sandbox")
}

func runRestart(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	var names []string
	if restartAll {
		sandboxes, err := sandbox.List()
		if err != nil {
			return fmt.Errorf("failed to list sandboxes: %w", err)
		}
		for _, sb := range sandboxes {
			if strings.HasPrefix(sb.Name, "cloma-") {
				names = append(names, sb.Name)
			}
		}
	} else {
		if len(args) == 0 {
			return fmt.Errorf("specify one or more sandbox names, or --all")
		}
		for _, arg := range args {
			name, err := workspace.ResolveSandboxName(arg)
			if err != nil {
				return fmt.Errorf("invalid sandbox name %q: %w", arg, err)
			}
			names = append(names, name)
		}
	}

	if len(names) == 0 {
		fmt.Println("No cloma-managed sandboxes found.")
		return nil
	}

	if err := sandbox.EnsureSandboxCLI(); err != nil {
		return fmt.Errorf("sandbox CLI required: %w\nHint: Install Docker Sandboxes (sbx) from https://docs.docker.com/ai/sandboxes/", err)
	}

	var errs []error
	for _, name := range names {
		exists, err := sandbox.Exists(name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !exists {
			fmt.Printf("Sandbox does not exist: %s\n", name)
			continue
		}
		fmt.Printf("Restarting sandbox: %s\n", name)
		if err := sandbox.Restart(name); err != nil {
			errs = append(errs, fmt.Errorf("failed to restart sandbox %s: %w", name, err))
			continue
		}
		if err := sandbox.TouchSandbox(name); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: could not record last-used time: %v\n", err)
		}
		fmt.Println("Restarted.")
	}
	return errors.Join(errs...)
}
