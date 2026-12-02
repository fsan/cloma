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

var startAll bool

var startCmd = &cobra.Command{
	Use:   "start [sandbox...]",
	Short: "Start one or more stopped sandboxes",
	Long: `Start stopped Docker sandboxes without launching an agent.

Pass one or more sandbox names or labels, or --all to start every
cloma-managed sandbox. Sandboxes that are already running are left alone.
The sandbox is preserved; use ` + "`cloma shell`" + ` to open a shell or
` + "`cloma run`" + ` to launch an agent.`,
	RunE: runStart,
}

func init() {
	rootCmd.AddCommand(startCmd)
	startCmd.Flags().BoolVar(&startAll, "all", false, "Start every cloma-managed sandbox")
}

func runStart(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	var names []string
	if startAll {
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
		running, err := sandbox.IsRunning(name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if running {
			fmt.Printf("Already running: %s\n", name)
			continue
		}

		fmt.Printf("Starting sandbox: %s\n", name)
		if err := sandbox.Start(name); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := sandbox.TouchSandbox(name); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not record last-used time: %v\n", err)
		}
		fmt.Println("Started.")
	}
	return errors.Join(errs...)
}
