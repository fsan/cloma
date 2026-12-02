package cmd

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var (
	policyName         string
	policyAllowPorts   []int
	policyBlockPorts   []int
	policyAllowDomains []string
	policyBlockDomains []string
	policyNoApply      bool
)

var policyCmd = &cobra.Command{
	Use:   "policy",
	Short: "Inspect and edit a sandbox network policy",
	Long: `Inspect and edit the effective network policy recorded for a sandbox.

Policies describe host ports reachable as host.docker.internal:<port> and
external domains the sandbox may (allow) or may not (block) reach. cloma also
always allows the Ollama port unless the policy blocks it.

Changes are applied to the sandbox immediately and recorded in the registry so
the next launch uses the same policy. Rules removed from the policy are revoked
before the new rules are applied; the sbx backend supports this, while the
legacy docker sandbox plugin may require recreating the sandbox for a removal
to take full effect (warnings are reported).`,
}

var policyShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show the recorded network policy",
	RunE:  runPolicyShow,
}

var policySetCmd = &cobra.Command{
	Use:   "set",
	Short: "Replace the recorded network policy and apply it",
	Long: `Replace a sandbox's network policy.

Pass any combination of --allow-ports, --allow-domains, --block-ports and
--block-domains. Omitted categories are cleared. Use --no-apply to record the
policy without contacting the sandbox (it will be applied on the next launch).

Examples:
  cloma policy set --name cloma-demo --allow-ports 3000,8080 --allow-domains api.github.com
  cloma policy set --name cloma-demo --block-domains ads.example.com
  cloma policy set --name cloma-demo                       # default policy (Ollama only)
  cloma policy set --name cloma-demo --allow-ports 3000 --no-apply`,
	RunE: runPolicySet,
}

func init() {
	rootCmd.AddCommand(policyCmd)
	policyCmd.AddCommand(policyShowCmd)
	policyCmd.AddCommand(policySetCmd)

	policyShowCmd.Flags().StringVarP(&policyName, "name", "n", "", "Sandbox name (required)")
	policySetCmd.Flags().StringVarP(&policyName, "name", "n", "", "Sandbox name (required)")
	policySetCmd.Flags().IntSliceVar(&policyAllowPorts, "allow-ports", nil, "Host ports the sandbox may reach (comma-separated)")
	policySetCmd.Flags().StringSliceVar(&policyAllowDomains, "allow-domains", nil, "External domains the sandbox may reach (comma-separated)")
	policySetCmd.Flags().IntSliceVar(&policyBlockPorts, "block-ports", nil, "Host ports the sandbox may not reach (comma-separated)")
	policySetCmd.Flags().StringSliceVar(&policyBlockDomains, "block-domains", nil, "External domains the sandbox may not reach (comma-separated)")
	policySetCmd.Flags().BoolVar(&policyNoApply, "no-apply", false, "Only record the policy; do not apply it now (additions apply on the next launch; removals may require recreating the sandbox)")
}

// PolicyOutput is the JSON envelope for `cloma policy show|set --json`.
type PolicyOutput struct {
	Policy        *sandbox.NetworkPolicy `json:"policy"`
	Effective     *sandbox.NetworkPolicy `json:"effective,omitempty"`
	Warnings      []string               `json:"warnings,omitempty"`
	Applied       bool                   `json:"applied,omitempty"`
	SandboxExists bool                   `json:"sandbox_exists,omitempty"`
}

func runPolicyShow(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}
	name, err := requirePolicyName()
	if err != nil {
		return err
	}

	policy, err := sandbox.GetStoredNetworkPolicy(name)
	if err != nil {
		return fmt.Errorf("failed to read network policy: %w", err)
	}

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(PolicyOutput{Policy: policy})
	}
	if policy == nil {
		fmt.Printf("No network policy recorded for %s.\n", name)
		return nil
	}
	fmt.Printf("Network policy for %s:\n  %s\n", name, policy.Summary())
	return nil
}

func runPolicySet(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}
	name, err := requirePolicyName()
	if err != nil {
		return err
	}

	next := &sandbox.NetworkPolicy{}
	if len(policyAllowPorts) > 0 || len(policyAllowDomains) > 0 {
		next.Allow = &sandbox.PolicyAllow{
			HostPorts: policyAllowPorts,
			Domains:   policyAllowDomains,
		}
	}
	if len(policyBlockPorts) > 0 || len(policyBlockDomains) > 0 {
		next.Block = &sandbox.PolicyBlock{
			HostPorts: policyBlockPorts,
			Domains:   policyBlockDomains,
		}
	}
	if err := next.Validate(); err != nil {
		return fmt.Errorf("invalid network policy: %w", err)
	}

	previous, _ := sandbox.GetStoredNetworkPolicy(name)
	ollamaPort := config.GetOllamaPort()
	effective := next.Effective(ollamaPort)

	exists := false
	applied := false
	cliAvailable := true
	var warnings []string
	if ensureErr := sandbox.EnsureSandboxCLI(); ensureErr != nil {
		cliAvailable = false
		warnings = append(warnings, "sandbox CLI unavailable; policy recorded only")
	} else if ok, existsErr := sandbox.Exists(name); existsErr != nil {
		warnings = append(warnings, fmt.Sprintf("could not check whether the sandbox exists: %v", existsErr))
	} else {
		exists = ok
	}
	if !cliAvailable {
		// Nothing to apply to.
	} else if !exists {
		warnings = append(warnings, "sandbox does not exist; the policy will be applied when it is created")
	} else if !policyNoApply {
		warnings = append(warnings, sandbox.ReplaceNetworkPolicy(name, previous, next, ollamaPort)...)
		applied = true
	}

	if err := sandbox.StoreNetworkPolicy(name, effective); err != nil {
		return fmt.Errorf("failed to record network policy: %w", err)
	}
	_ = sandbox.TouchSandbox(name)

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(PolicyOutput{
			Policy:        next,
			Effective:     effective,
			Warnings:      warnings,
			Applied:       applied,
			SandboxExists: exists,
		})
	}

	fmt.Printf("Network policy for %s:\n  %s\n", name, effective.Summary())
	if applied {
		fmt.Println("Applied to the sandbox.")
	} else if policyNoApply {
		fmt.Println("Recorded only (--no-apply).")
	}
	for _, warning := range warnings {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
	}
	return nil
}

func requirePolicyName() (string, error) {
	if policyName == "" {
		return "", fmt.Errorf("--name is required")
	}
	name, err := workspace.ResolveSandboxName(policyName)
	if err != nil {
		return "", fmt.Errorf("invalid sandbox name %q: %w", policyName, err)
	}
	return name, nil
}
