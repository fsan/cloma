package netmon

import (
	"bytes"
	"context"
	_ "embed"
	"fmt"
	"os/exec"
	"time"

	"github.com/fsan/cloma/internal/sandbox"
)

// snapshotScript is executed as root inside a sandbox to read its sockets.
//
//go:embed snapshot.sh
var snapshotScript string

// DefaultSnapshotTimeout bounds one in-sandbox inspection.
const DefaultSnapshotTimeout = 15 * time.Second

// ExecFunc runs a command inside a sandbox and returns its stdout.
type ExecFunc func(ctx context.Context, sandboxName string, args ...string) (string, error)

// Collector reads socket snapshots from sandboxes.
type Collector struct {
	// Exec runs a command inside a sandbox. Defaults to execInSandbox.
	Exec ExecFunc
	// Timeout bounds one snapshot. Defaults to DefaultSnapshotTimeout.
	Timeout time.Duration
}

// Snapshot inspects one sandbox and parses the result.
func (c *Collector) Snapshot(ctx context.Context, sandboxName string) (Snapshot, error) {
	exec := c.Exec
	if exec == nil {
		exec = execInSandbox
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultSnapshotTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	output, err := exec(ctx, sandboxName, "/bin/sh", "-c", snapshotScript)
	if err != nil {
		return Snapshot{}, err
	}
	return ParseSnapshot([]byte(output))
}

// execInSandbox runs a command as root inside the sandbox. sbx has no
// --privileged flag; the legacy docker sandbox plugin needs it to run as root.
func execInSandbox(ctx context.Context, sandboxName string, args ...string) (string, error) {
	backend := sandbox.DetectBackend()
	cmdArgs := []string{"exec"}
	if !backend.IsSBX() {
		cmdArgs = append(cmdArgs, "--privileged")
	}
	cmdArgs = append(cmdArgs, "-u", "root", sandboxName)
	cmdArgs = append(cmdArgs, args...)

	cmd := exec.CommandContext(ctx, backend.Binary, backend.Args(cmdArgs...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("timed out inspecting sandbox %s: %w", sandboxName, ctx.Err())
		}
		return "", sandbox.CommandError(fmt.Sprintf("failed to inspect sandbox %s", sandboxName), err, stderr.Bytes())
	}
	return stdout.String(), nil
}

// SandboxSource is the production Source: it discovers sandboxes with the
// sandbox CLI and inspects them with the embedded collector.
type SandboxSource struct {
	// Exec runs commands inside sandboxes. Defaults to execInSandbox.
	Exec ExecFunc
	// PolicyEnabled enables the `sbx policy log` source.
	PolicyEnabled bool
	// Collector is used for socket snapshots.
	Collector *Collector
}

// NewSandboxSource returns a Source backed by the installed sandbox CLI.
func NewSandboxSource() *SandboxSource {
	return &SandboxSource{
		Exec:          execInSandbox,
		PolicyEnabled: true,
	}
}

// Sandboxes lists every sandbox known to the CLI, with cloma metadata when
// available.
func (s *SandboxSource) Sandboxes(ctx context.Context) ([]SandboxStatus, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	list, err := sandbox.ListContext(ctx)
	if err != nil {
		return nil, err
	}

	statuses := make([]SandboxStatus, 0, len(list))
	for _, sb := range list {
		status := sb.Status
		if status == "" {
			status = sb.State
		}
		agent, _ := sandbox.GetStoredAgent(sb.Name)
		statuses = append(statuses, SandboxStatus{Name: sb.Name, Status: status, Agent: agent})
	}
	return statuses, nil
}

// Snapshot inspects one sandbox.
func (s *SandboxSource) Snapshot(ctx context.Context, sandboxName string) (Snapshot, error) {
	collector := s.Collector
	if collector == nil {
		collector = &Collector{Exec: s.Exec}
	}
	if collector.Exec == nil {
		collector.Exec = s.Exec
	}
	return collector.Snapshot(ctx, sandboxName)
}

// Policy fetches the sandbox proxy policy log.
func (s *SandboxSource) Policy(ctx context.Context, sandboxName string) (*PolicyLog, error) {
	if !s.PolicyEnabled {
		return nil, ErrPolicyUnsupported
	}
	return fetchPolicyLog(ctx, sandboxName)
}
