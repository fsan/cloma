package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/fsan/cloma/internal/config"
	"github.com/fsan/cloma/internal/sandbox"
	"github.com/fsan/cloma/internal/workspace"
	"github.com/spf13/cobra"
)

var (
	portsName     string
	portsHost     int
	portsSandbox  int
	portsProtocol string
)

var portsCmd = &cobra.Command{
	Use:   "ports",
	Short: "List, publish and unpublish sandbox ports",
	Long: `Manage host-to-sandbox port mappings.

Publishing uses ` + "`sbx port publish`" + `: the host side binds loopback only, and the
service inside the sandbox must listen on 0.0.0.0 (not 127.0.0.1). Mappings are
recorded in cloma's registry so ` + "`cloma list`" + ` and the menu bar app can show and
remove them. Published mappings persist across sandbox restarts.`,
}

var portsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List recorded port mappings",
	RunE:  runPortsList,
}

var portsPublishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Publish a sandbox port on the host loopback",
	Long: `Publish a sandbox port.

Example:
  cloma ports publish --name cloma-demo --host 8080 --sandbox 3000
  cloma ports publish --name cloma-demo --host 5353 --sandbox 53 --protocol udp`,
	RunE: runPortsPublish,
}

var portsUnpublishCmd = &cobra.Command{
	Use:   "unpublish",
	Short: "Remove a published port mapping",
	RunE:  runPortsUnpublish,
}

func init() {
	rootCmd.AddCommand(portsCmd)
	portsCmd.AddCommand(portsListCmd, portsPublishCmd, portsUnpublishCmd)

	portsListCmd.Flags().StringVarP(&portsName, "name", "n", "", "Sandbox name (default: all cloma-managed sandboxes)")
	for _, cmd := range []*cobra.Command{portsPublishCmd, portsUnpublishCmd} {
		cmd.Flags().StringVarP(&portsName, "name", "n", "", "Sandbox name (required)")
		cmd.Flags().IntVar(&portsHost, "host", 0, "Host loopback port (required)")
		cmd.Flags().IntVar(&portsSandbox, "sandbox", 0, "Port inside the sandbox (required)")
		cmd.Flags().StringVar(&portsProtocol, "protocol", "tcp4", "Protocol: tcp, tcp4, tcp6, udp, udp4 or udp6")
	}
}

// PortRecord is one published mapping with its owning sandbox.
type PortRecord struct {
	Sandbox string `json:"sandbox"`
	sandbox.PublishedPort
}

// PortsOutput is the JSON envelope for `cloma ports ... --json`.
type PortsOutput struct {
	Ports []PortRecord `json:"ports"`
}

func runPortsList(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}

	var records = make([]PortRecord, 0)
	if portsName != "" {
		name, err := workspace.ResolveSandboxName(portsName)
		if err != nil {
			return fmt.Errorf("invalid sandbox name %q: %w", portsName, err)
		}
		ports, err := sandbox.GetStoredPorts(name)
		if err != nil {
			return err
		}
		for _, port := range ports {
			records = append(records, PortRecord{Sandbox: name, PublishedPort: port})
		}
	} else {
		sandboxes, err := sandbox.List()
		if err != nil {
			return fmt.Errorf("failed to list sandboxes: %w", err)
		}
		for _, sb := range sandboxes {
			if !strings.HasPrefix(sb.Name, "cloma-") {
				continue
			}
			ports, err := sandbox.GetStoredPorts(sb.Name)
			if err != nil {
				continue
			}
			for _, port := range ports {
				records = append(records, PortRecord{Sandbox: sb.Name, PublishedPort: port})
			}
		}
	}

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(PortsOutput{Ports: records})
	}
	if len(records) == 0 {
		fmt.Println("No published ports recorded.")
		return nil
	}
	fmt.Printf("%-44s %-10s %-12s %-8s %s\n", "SANDBOX", "HOST", "SANDBOX", "PROTOCOL", "CREATED")
	fmt.Println(strings.Repeat("-", 96))
	for _, record := range records {
		created := "-"
		if !record.Created.IsZero() {
			created = record.Created.Format("2006-01-02 15:04:05")
		}
		fmt.Printf("%-44s %-10d %-12d %-8s %s\n",
			record.Sandbox, record.HostPort, record.SandboxPort,
			sandbox.NormalizePortProtocol(record.Protocol), created)
	}
	return nil
}

func runPortsPublish(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}
	name, err := requirePortsName()
	if err != nil {
		return err
	}

	port, err := sandbox.PublishPort(name, portsHost, portsSandbox, portsProtocol)
	if err != nil {
		return err
	}

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			Port sandbox.PublishedPort `json:"port"`
		}{Port: port})
	}
	fmt.Printf("Published %s (sandbox %s)\n", sandbox.DescribePort(port), name)
	return nil
}

func runPortsUnpublish(cmd *cobra.Command, args []string) error {
	if err := config.Initialize(); err != nil {
		return fmt.Errorf("failed to initialize config: %w", err)
	}
	name, err := requirePortsName()
	if err != nil {
		return err
	}
	if err := sandbox.UnpublishPort(name, portsHost, portsSandbox, portsProtocol); err != nil {
		return err
	}
	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(struct {
			OK bool `json:"ok"`
		}{OK: true})
	}
	fmt.Printf("Unpublished host port %d -> sandbox port %d/%s\n",
		portsHost, portsSandbox, sandbox.NormalizePortProtocol(portsProtocol))
	return nil
}

func requirePortsName() (string, error) {
	if portsName == "" {
		return "", fmt.Errorf("--name is required")
	}
	name, err := workspace.ResolveSandboxName(portsName)
	if err != nil {
		return "", fmt.Errorf("invalid sandbox name %q: %w", portsName, err)
	}
	return name, nil
}
