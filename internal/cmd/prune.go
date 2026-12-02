package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/spf13/cobra"
)

var (
	pruneForce      bool
	pruneAll        bool
	pruneRegistry   bool
	pruneWorkspaces bool
	pruneTmpfs      bool
	pruneCaptures   bool
	pruneVM         bool
	pruneOlderThan  string
)

var pruneCmd = &cobra.Command{
	Use:   "prune",
	Short: "Find and remove leftover files from deleted sandboxes",
	Long: `Find leftover data that belongs to sandboxes which no longer exist.

cloma keeps a few things outside the sandbox itself:

  registry    ~/.cloma/sandboxes/<name> metadata files
  workspace   scratch directories under ~/.cloma/workspaces
  tmpfs       --tempfs mount points and /tmp fallback directories
  capture     completed/failed pcap and metadata under ~/.cloma/net/captures
  vm          Docker sandbox VM state under ~/.docker/sandboxes/vm

When a sandbox is removed outside cloma (or a removal was interrupted), these
can be left behind. Running ` + "`cloma prune`" + ` inspects them and reports how much
space they use. Nothing is deleted unless --force is passed.

Safety: a workspace or VM directory is only considered leftover when no live
sandbox references it, and only cloma-managed paths are ever touched. Docker VM
directories additionally require a cloma registry entry or a tombstone written
when cloma removed the sandbox. A directory that merely starts with "cloma-" is
reported as unverified and is never deleted. The sandbox CLI must be working,
because without a trustworthy list of live sandboxes cloma refuses to guess.

Examples:
  cloma prune                          # inspect everything
  cloma prune --json                   # machine-readable report
  cloma prune --force --all            # remove every leftover category
  cloma prune --force --workspaces     # remove only scratch workspaces
  cloma prune --force --captures       # remove completed network captures
  cloma prune --force --tmpfs --vm     # remove only ephemeral workspaces + VM state
  cloma prune --older-than 30d         # only items untouched for 30+ days
  cloma prune --force --workspaces --older-than 30d`,
	RunE: runPrune,
}

func init() {
	rootCmd.AddCommand(pruneCmd)
	pruneCmd.Flags().BoolVarP(&pruneForce, "force", "f", false, "Actually delete the selected leftover data (default: inspect only)")
	pruneCmd.Flags().BoolVar(&pruneAll, "all", false, "Select every leftover category")
	pruneCmd.Flags().BoolVar(&pruneRegistry, "registry", false, "Sandbox metadata files in ~/.cloma/sandboxes")
	pruneCmd.Flags().BoolVar(&pruneWorkspaces, "workspaces", false, "Scratch workspaces in ~/.cloma/workspaces")
	pruneCmd.Flags().BoolVar(&pruneTmpfs, "tmpfs", false, "Ephemeral --tempfs workspaces (mounts and /tmp fallback dirs)")
	pruneCmd.Flags().BoolVar(&pruneCaptures, "captures", false, "Completed/failed network capture files under ~/.cloma/net/captures")
	pruneCmd.Flags().BoolVar(&pruneVM, "vm", false, "Docker sandbox VM state under ~/.docker/sandboxes/vm")
	pruneCmd.Flags().StringVar(&pruneOlderThan, "older-than", "", "Only include items untouched for at least this duration (e.g. 7d, 30d, 12h)")
}

// PruneOutput is the JSON envelope for `cloma prune --json`.
type PruneOutput struct {
	Report *sandbox.DanglingReport `json:"report"`
	Result *sandbox.CleanResult    `json:"result,omitempty"`
}

func runPrune(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	var kinds []sandbox.DanglingKind
	if pruneRegistry {
		kinds = append(kinds, sandbox.DanglingRegistry)
	}
	if pruneWorkspaces {
		kinds = append(kinds, sandbox.DanglingWorkspace)
	}
	if pruneTmpfs {
		kinds = append(kinds, sandbox.DanglingTmpfs)
	}
	if pruneCaptures {
		kinds = append(kinds, sandbox.DanglingCapture)
	}
	if pruneVM {
		kinds = append(kinds, sandbox.DanglingVM)
	}
	if pruneAll {
		kinds = sandbox.AllDanglingKinds()
	}
	if len(kinds) == 0 {
		if pruneForce {
			return fmt.Errorf("refusing to delete without a category: pass --all or an explicit category (--registry, --workspaces, --tmpfs, --vm)")
		}
		kinds = sandbox.AllDanglingKinds()
	}
	kinds, err := sandbox.ParseDanglingKinds(kindsToStrings(kinds))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	olderThan, err := parseOlderThan(pruneOlderThan)
	if err != nil {
		return err
	}
	opts := sandbox.DanglingOptions{OlderThan: olderThan}

	var report *sandbox.DanglingReport
	var result *sandbox.CleanResult
	if pruneForce {
		report, result, err = sandbox.CleanDanglingWithOptions(ctx, kinds, opts)
	} else {
		report, err = sandbox.ScanDanglingWithOptions(ctx, opts)
	}
	if err != nil {
		return err
	}

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(PruneOutput{Report: report, Result: result}); err != nil {
			return err
		}
	} else {
		outputPruneText(report, result)
	}

	if result != nil && len(result.Errors) > 0 {
		return fmt.Errorf("%d leftover item(s) could not be removed", len(result.Errors))
	}
	return nil
}

func kindsToStrings(kinds []sandbox.DanglingKind) []string {
	out := make([]string, len(kinds))
	for i, kind := range kinds {
		out[i] = string(kind)
	}
	return out
}

func outputPruneText(report *sandbox.DanglingReport, result *sandbox.CleanResult) {
	fmt.Println("Leftover cloma data")
	if report.OlderThanSeconds > 0 {
		fmt.Printf("Retention: untouched for at least %s\n", humanDuration(time.Duration(report.OlderThanSeconds)*time.Second))
	}
	fmt.Println()

	for _, cat := range report.Categories {
		label := cat.Label
		if label == "" {
			label = string(cat.Kind)
		}
		noun := "items"
		if cat.Count == 1 {
			noun = "item"
		}
		cleanable := ""
		if !cat.Cleanable {
			cleanable = " (kept)"
		}
		fmt.Printf("  %-26s %3d %-5s %10s%s\n", label, cat.Count, noun, humanBytesInt(cat.SizeBytes), cleanable)
	}
	fmt.Printf("  %-26s %3d %-5s %10s\n", "Total detected", len(report.Items), itemsNoun(len(report.Items)), humanBytesInt(report.TotalSizeBytes))
	fmt.Printf("  %-26s %3d %-5s %10s\n", "Reclaimable", countVerified(report.Items), itemsNoun(countVerified(report.Items)), humanBytesInt(report.ReclaimableBytes))
	if report.UnverifiedBytes > 0 {
		unverifiedCount := len(report.Items) - countVerified(report.Items)
		fmt.Printf("  %-26s %3d %-5s %10s\n", "Unverified (not deleted)", unverifiedCount, itemsNoun(unverifiedCount), humanBytesInt(report.UnverifiedBytes))
	}
	fmt.Println()

	if len(report.Items) == 0 {
		fmt.Println("No leftover data found — everything is accounted for.")
		return
	}

	fmt.Println("Items:")
	for _, item := range report.Items {
		mounted := ""
		if item.Mounted {
			mounted = " (mounted)"
		}
		kindLabel := "[" + string(item.Kind) + "]"
		fmt.Printf("  %-14s %-34s %10s%s\n", kindLabel, item.Name, humanBytesInt(item.SizeBytes), mounted)
		fmt.Printf("              %s\n", item.Path)
		detail := item.Reason
		if !item.Verified {
			if detail != "" {
				detail += " · "
			}
			detail += "UNVERIFIED — not cloma-owned, not removed"
		}
		if item.Evidence != "" {
			if detail != "" {
				detail += " · "
			}
			detail += "evidence: " + item.Evidence
		}
		if item.Kind == sandbox.DanglingCapture && item.Files > 1 {
			if detail != "" {
				detail += " · "
			}
			detail += fmt.Sprintf("%d files", item.Files)
		}
		if !item.Modified.IsZero() {
			if detail != "" {
				detail += " · "
			}
			detail += "modified " + item.Modified.Format("2006-01-02 15:04")
		}
		if detail != "" {
			fmt.Printf("              %s\n", detail)
		}
	}
	fmt.Println()

	if len(report.Warnings) > 0 {
		fmt.Println("Warnings:")
		for _, warning := range report.Warnings {
			fmt.Printf("  ! %s\n", warning)
		}
		fmt.Println()
	}

	if result == nil {
		fmt.Println("Nothing was deleted. To reclaim cloma-owned space:")
		fmt.Println("  cloma prune --force --all")
		fmt.Println("  cloma prune --force --workspaces   # or pick categories")
		if report.UnverifiedBytes > 0 {
			fmt.Println()
			fmt.Println("Unverified VM state is reported for visibility but never deleted by cloma.")
			fmt.Println("Inspect those directories with Docker's sandbox tooling before removing them manually.")
		}
		return
	}

	fmt.Printf("Removed %d item(s), freeing %s.\n", result.RemovedCount, humanBytesInt(result.FreedBytes))
	for _, item := range result.Removed {
		paths := item.Paths
		if len(paths) == 0 {
			paths = []string{item.Path}
		}
		for _, path := range paths {
			fmt.Printf("  ✓ %s\n", path)
		}
	}
	for _, failure := range result.Errors {
		fmt.Printf("  ✗ %s: %s\n", failure.Path, failure.Error)
	}
}

func itemsNoun(n int) string {
	if n == 1 {
		return "item "
	}
	return "items"
}

func countVerified(items []sandbox.DanglingItem) int {
	n := 0
	for _, item := range items {
		if item.Verified {
			n++
		}
	}
	return n
}

// parseOlderThan parses a retention duration. Go durations are accepted
// directly; a trailing d or w is shorthand for days and weeks (e.g. 30d).
func parseOlderThan(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "0" {
		return 0, nil
	}
	if strings.HasSuffix(value, "d") || strings.HasSuffix(value, "w") {
		unit := value[len(value)-1]
		number := strings.TrimSpace(value[:len(value)-1])
		n, err := strconv.ParseFloat(number, 64)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid --older-than %q: expected a positive number followed by d, w, or a Go duration", value)
		}
		hours := n * 24
		if unit == 'w' {
			hours *= 7
		}
		return time.Duration(hours * float64(time.Hour)), nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid --older-than %q: %w", value, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid --older-than %q: duration must be positive", value)
	}
	return d, nil
}

// humanDuration renders a retention duration in a compact form (e.g. 30d).
func humanDuration(d time.Duration) string {
	switch {
	case d >= 7*24*time.Hour && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	case d >= 24*time.Hour:
		return fmt.Sprintf("%.1fd", d.Hours()/24)
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return d.Round(time.Minute).String()
	}
}
