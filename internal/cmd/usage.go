package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var usageCmd = &cobra.Command{
	Use:     "usage [sandbox...]",
	Aliases: []string{"stats"},
	Short:   "Show CPU, memory and disk usage for sandboxes",
	Long: `Show resource usage for running cloma sandboxes.

Usage is sampled from inside each running sandbox: CPU share from /proc/stat,
memory from /proc/meminfo, and disk usage from df. Stopped sandboxes are listed
without measurements (sampling them would start them).

With no arguments every cloma-managed sandbox is shown. Pass one or more
sandbox names or labels to limit the output.

Use --json for machine-readable output (the menu bar app does this).`,
	RunE: runUsage,
}

func init() {
	rootCmd.AddCommand(usageCmd)
}

// UsageOutput is the JSON envelope for `cloma usage --json`.
type UsageOutput struct {
	Usage []sandbox.SandboxUsage `json:"usage"`
}

func runUsage(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	names := make([]string, 0, len(args))
	for _, arg := range args {
		name, err := workspace.ResolveSandboxName(arg)
		if err != nil {
			return fmt.Errorf("invalid sandbox name %q: %w", arg, err)
		}
		names = append(names, name)
	}

	usage, err := sandbox.UsageFor(context.Background(), names)
	if err != nil {
		return fmt.Errorf("failed to read sandbox usage: %w", err)
	}

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(UsageOutput{Usage: usage})
	}
	return outputUsageText(usage)
}

func outputUsageText(usage []sandbox.SandboxUsage) error {
	if len(usage) == 0 {
		fmt.Println("No cloma-managed sandboxes found.")
		return nil
	}

	fmt.Printf("%-44s %-8s %-24s %-24s %s\n", "NAME", "CPU", "MEMORY", "DISK", "STATE")
	fmt.Println(strings.Repeat("-", 116))
	for _, u := range usage {
		if !u.Running {
			state := "stopped"
			if u.Error != "" {
				state = u.Error
			}
			fmt.Printf("%-44s %-8s %-24s %-24s %s\n", u.Name, "-", "-", "-", state)
			continue
		}
		cpu := fmt.Sprintf("%.1f%%", u.CPUPercent)
		if u.CPUCores > 0 {
			cpu = fmt.Sprintf("%.1f%%/%dc", u.CPUPercent, u.CPUCores)
		}
		mem := fmt.Sprintf("%s / %s", humanBytes(u.MemUsedBytes), humanBytes(u.MemTotalBytes))
		if u.MemTotalBytes == 0 {
			mem = "-"
		}
		disk := fmt.Sprintf("%s / %s", humanBytes(u.DiskUsedBytes), humanBytes(u.DiskTotalBytes))
		if u.DiskTotalBytes == 0 {
			disk = "-"
		}
		state := "running"
		if u.Error != "" {
			state = "error: " + u.Error
		}
		fmt.Printf("%-44s %-8s %-24s %-24s %s\n", u.Name, cpu, mem, disk, state)
	}
	return nil
}

// humanBytes renders a byte count with binary units.
func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit && exp < 5; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	return fmt.Sprintf("%.1f %s", float64(n)/float64(div), units[exp])
}

// humanBytesInt is the signed variant used by prune output.
func humanBytesInt(n int64) string {
	if n < 0 {
		return "-" + humanBytes(uint64(-n))
	}
	return humanBytes(uint64(n))
}
