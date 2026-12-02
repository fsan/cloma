package sandbox

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrPortPublishUnsupported is returned when the installed backend cannot
// publish ports. The standalone sbx CLI has `sbx port publish`; the legacy
// `docker sandbox` plugin has no equivalent.
var ErrPortPublishUnsupported = errors.New("port publishing requires the standalone sbx CLI (Docker Sandboxes)")

var validPortProtocols = map[string]bool{
	"tcp":  true,
	"tcp4": true,
	"tcp6": true,
	"udp":  true,
	"udp4": true,
	"udp6": true,
}

// NormalizePortProtocol lowercases a protocol and defaults it to tcp4, the
// sbx default (loopback-only IPv4).
func NormalizePortProtocol(protocol string) string {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if protocol == "" {
		return "tcp4"
	}
	return protocol
}

// ValidatePortMapping checks a host/sandbox port pair and protocol.
func ValidatePortMapping(hostPort, sandboxPort int, protocol string) error {
	if hostPort < 1 || hostPort > 65535 {
		return fmt.Errorf("host port %d out of range (1-65535)", hostPort)
	}
	if sandboxPort < 1 || sandboxPort > 65535 {
		return fmt.Errorf("sandbox port %d out of range (1-65535)", sandboxPort)
	}
	if !validPortProtocols[NormalizePortProtocol(protocol)] {
		return fmt.Errorf("unsupported protocol %q (want tcp, tcp4, tcp6, udp, udp4 or udp6)", protocol)
	}
	return nil
}

// PublishPort maps a sandbox port to a host loopback port using
// `sbx port publish` and records the mapping in the registry. Publishing a
// port on a stopped sandbox starts it briefly (the backend behavior); the
// mapping persists across restarts.
func PublishPort(sandboxName string, hostPort, sandboxPort int, protocol string) (PublishedPort, error) {
	if err := ValidatePortMapping(hostPort, sandboxPort, protocol); err != nil {
		return PublishedPort{}, err
	}
	protocol = NormalizePortProtocol(protocol)

	backend := DetectBackend()
	if !backend.IsSBX() {
		return PublishedPort{}, ErrPortPublishUnsupported
	}

	spec := fmt.Sprintf("%d:%d/%s", hostPort, sandboxPort, protocol)
	output, err := backend.Command("port", "publish", sandboxName, spec).CombinedOutput()
	if err != nil {
		return PublishedPort{}, CommandError(
			fmt.Sprintf("failed to publish host port %d to sandbox port %d", hostPort, sandboxPort), err, output)
	}

	port := PublishedPort{
		HostPort:    hostPort,
		SandboxPort: sandboxPort,
		Protocol:    protocol,
		Created:     time.Now(),
	}
	if err := AddStoredPort(sandboxName, port); err != nil {
		return port, fmt.Errorf("port published but could not be recorded: %w", err)
	}
	_ = TouchSandbox(sandboxName)
	return port, nil
}

// UnpublishPort removes a published mapping with `sbx port unpublish` and
// drops it from the registry.
func UnpublishPort(sandboxName string, hostPort, sandboxPort int, protocol string) error {
	if err := ValidatePortMapping(hostPort, sandboxPort, protocol); err != nil {
		return err
	}
	protocol = NormalizePortProtocol(protocol)

	backend := DetectBackend()
	if !backend.IsSBX() {
		return ErrPortPublishUnsupported
	}

	spec := fmt.Sprintf("%d:%d/%s", hostPort, sandboxPort, protocol)
	specs := []string{
		spec,
		fmt.Sprintf("%d:%d", hostPort, sandboxPort),
		fmt.Sprintf("%d", sandboxPort),
	}
	var lastErr error
	var lastOutput []byte
	for _, candidate := range specs {
		output, err := backend.Command("port", "unpublish", sandboxName, candidate).CombinedOutput()
		if err == nil {
			return RemoveStoredPort(sandboxName, hostPort, sandboxPort, protocol)
		}
		msg := strings.ToLower(string(output))
		if strings.Contains(msg, "not found") || strings.Contains(msg, "no matching") {
			// The mapping is already absent in the backend; clear our record too.
			return RemoveStoredPort(sandboxName, hostPort, sandboxPort, protocol)
		}
		lastErr = err
		lastOutput = output
	}
	return CommandError(
		fmt.Sprintf("failed to unpublish host port %d to sandbox port %d", hostPort, sandboxPort), lastErr, lastOutput)
}

// DescribePort renders a mapping for display.
func DescribePort(p PublishedPort) string {
	return fmt.Sprintf("127.0.0.1:%d -> %d/%s", p.HostPort, p.SandboxPort, NormalizePortProtocol(p.Protocol))
}
