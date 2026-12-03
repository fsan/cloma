package sandbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// jsonMarshal is a small wrapper around json.Marshal so the registry can encode
// metadata without importing encoding/json at every call site.
func jsonMarshal(v interface{}) ([]byte, error) {
	return json.Marshal(v)
}

// jsonUnmarshal is a small wrapper around json.Unmarshal.
func jsonUnmarshal(data []byte, v interface{}) error {
	return json.Unmarshal(data, v)
}

// sandboxRegistryDir is the subdirectory inside the cloma state directory
// used to store the workspace path associated with each sandbox. Each file is
// named after the sandbox and contains the absolute workspace path that the
// sandbox was created with.
const sandboxRegistryDir = "sandboxes"

// StateDir returns cloma's state directory (~/.cloma). It mirrors the path
// used by internal/config, without requiring config initialization.
func StateDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	return filepath.Join(home, ".cloma")
}

// registryPath returns the path to the workspace file for a given sandbox name.
func registryPath(sandboxName string) string {
	return filepath.Join(StateDir(), sandboxRegistryDir, sandboxName)
}

// sandboxMeta is the JSON envelope stored in each registry file. It records
// the workspace path, the agent type, the creation time, and the effective
// network policy for a sandbox.
//
// For backward compatibility, older registry files contain only the workspace
// path as plain text. GetMetadata detects this and treats the whole file
// contents as the workspace path with an empty agent and a zero creation time
// (falling back to the file's modification time).
type sandboxMeta struct {
	Workspace string    `json:"workspace"`
	Agent     string    `json:"agent,omitempty"`
	Created   time.Time `json:"created,omitempty"`

	// Model, OllamaPort and LaunchFlags record the effective `cloma run`
	// parameters from the last launch so a later `cloma run --name <sandbox>`
	// can reuse them without repeating the flags. Environment variables are
	// deliberately not recorded (they often hold secrets).
	Model       string `json:"model,omitempty"`
	OllamaPort  int    `json:"ollama_port,omitempty"`
	LaunchFlags string `json:"launch_flags,omitempty"`

	// LastUsed is updated whenever cloma launches, starts, stops, or opens a
	// shell in the sandbox. The menu bar app uses it to sort by idle time and
	// to prompt about stopped sandboxes that have not been used in a while.
	LastUsed time.Time `json:"last_used,omitempty"`

	// NetworkPolicy is the effective network policy applied at the last
	// launch (host ports allowed/blocked plus domains), so `cloma list`
	// and the menu bar app can show what the sandbox may reach. Nil for
	// sandboxes launched before policies were recorded.
	NetworkPolicy *NetworkPolicy `json:"network_policy,omitempty"`

	// Template records the template layer applied at the last launch, so
	// `cloma list` and the menu bar app can show which template is in use.
	// Nil when the sandbox has no template.
	Template *TemplateInfo `json:"template,omitempty"`

	// Ports records host-to-sandbox port mappings published with
	// `cloma ports publish`, so the menu bar app can show and unpublish them.
	Ports []PublishedPort `json:"ports,omitempty"`
}

// PublishedPort is a host port mapping published for a sandbox.
type PublishedPort struct {
	HostPort    int       `json:"host_port"`
	SandboxPort int       `json:"sandbox_port"`
	Protocol    string    `json:"protocol,omitempty"`
	Created     time.Time `json:"created,omitempty"`
}

// TemplateInfo records the template layer associated with a sandbox. The hash
// is the content hash of the payload as resolved on the host; it lets the CLI
// and UI show exactly which version of a template was applied.
type TemplateInfo struct {
	Name      string    `json:"name,omitempty"`
	Source    string    `json:"source,omitempty"`
	Hash      string    `json:"hash,omitempty"`
	AppliedAt time.Time `json:"applied_at,omitempty"`
}

// ShortHash returns the first 12 characters of the hash for display.
func (t *TemplateInfo) ShortHash() string {
	if t == nil {
		return ""
	}
	if len(t.Hash) > 12 {
		return t.Hash[:12]
	}
	return t.Hash
}

// StoreWorkspace records the workspace path associated with a sandbox name.
// This is used to detect whether a subsequent run with the same --name should
// reuse the existing sandbox or rebuild it because the workspace changed.
//
// The agent and creation time are also recorded so the list/UI can group by
// agent and sort by creation. When the sandbox already exists with the same
// workspace, the existing metadata (agent/created) is preserved.
func StoreWorkspace(sandboxName, workspace string) error {
	return StoreMetadata(sandboxName, workspace, "")
}

// StoreMetadata records the workspace path, agent, and creation time for a
// sandbox. When agent is empty and a record already exists, the existing agent
// is preserved (so a reuse-run that doesn't pass the agent doesn't wipe it).
// The creation time is set to now only when creating a new record; on reuse it
// is preserved.
func StoreMetadata(sandboxName, workspace, agent string) error {
	meta := sandboxMeta{Workspace: workspace, Agent: agent, Created: time.Now(), LastUsed: time.Now()}

	// Preserve existing agent/created when reusing an existing record and the
	// caller did not supply a new agent.
	if existing, err := readMeta(sandboxName); err == nil && existing.Workspace == workspace {
		if agent == "" {
			meta.Agent = existing.Agent
		}
		if !existing.Created.IsZero() {
			meta.Created = existing.Created
		}
	}

	if err := writeMeta(sandboxName, meta); err != nil {
		return err
	}
	// A recreated sandbox is live cloma state again; its old removal tombstone
	// is no longer needed as an ownership claim.
	_ = RemoveTombstone(sandboxName)
	return nil
}

// writeMeta atomically writes a metadata record, creating the registry
// directory if needed. Callers own the merge logic so unrelated fields are
// preserved when updating one section.
func writeMeta(sandboxName string, meta sandboxMeta) error {
	data, err := jsonMarshal(meta)
	if err != nil {
		return fmt.Errorf("failed to encode metadata for sandbox %s: %w", sandboxName, err)
	}
	dir := filepath.Dir(registryPath(sandboxName))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create sandbox registry directory: %w", err)
	}
	path := registryPath(sandboxName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return fmt.Errorf("failed to write metadata for sandbox %s: %w", sandboxName, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to store metadata for sandbox %s: %w", sandboxName, err)
	}
	return nil
}

// TouchSandbox records that a sandbox was used now, preserving every other
// metadata field. It is a no-op when no record exists, so it is safe to call
// after a successful start/stop/shell/launch without checking first.
func TouchSandbox(sandboxName string) error {
	meta, err := readMeta(sandboxName)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	meta.LastUsed = time.Now()
	return writeMeta(sandboxName, meta)
}

// GetLastUsed returns the recorded last-use time. It falls back to the
// creation time, and then to the registry file's modification time, so an
// older record still yields a useful age.
func GetLastUsed(sandboxName string) (time.Time, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return time.Time{}, err
	}
	if !meta.LastUsed.IsZero() {
		return meta.LastUsed, nil
	}
	if !meta.Created.IsZero() {
		return meta.Created, nil
	}
	info, err := os.Stat(registryPath(sandboxName))
	if err != nil {
		return time.Time{}, nil
	}
	return info.ModTime(), nil
}

// tombstoneDir is the subdirectory of the cloma state directory that holds
// ownership records for sandboxes cloma has removed. A tombstone survives the
// registry entry, which lets `cloma prune` prove that a leftover Docker VM
// directory was created by cloma instead of merely sharing the cloma- prefix.
const tombstoneDir = "tombstones"

// tombstoneRecord is the ownership proof written when cloma removes a sandbox.
type tombstoneRecord struct {
	Name      string    `json:"name"`
	Workspace string    `json:"workspace,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	Created   time.Time `json:"created,omitempty"`
	RemovedAt time.Time `json:"removed_at"`
}

func tombstonePath(sandboxName string) string {
	return filepath.Join(StateDir(), tombstoneDir, sandboxName+".json")
}

// WriteTombstone records that cloma owned and removed a sandbox. It is a no-op
// when no registry entry exists: without one, cloma cannot claim that it
// created the sandbox. The tombstone is intentionally kept after the registry
// entry is deleted so Docker VM state left behind by the backend can be safely
// attributed to cloma later.
func WriteTombstone(sandboxName string) error {
	meta, err := readMeta(sandboxName)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	record := tombstoneRecord{
		Name:      sandboxName,
		Workspace: meta.Workspace,
		Agent:     meta.Agent,
		Created:   meta.Created,
		RemovedAt: time.Now(),
	}
	data, err := jsonMarshal(record)
	if err != nil {
		return fmt.Errorf("failed to encode tombstone for sandbox %s: %w", sandboxName, err)
	}
	dir := filepath.Dir(tombstonePath(sandboxName))
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create tombstone directory: %w", err)
	}
	path := tombstonePath(sandboxName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return fmt.Errorf("failed to write tombstone for sandbox %s: %w", sandboxName, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to store tombstone for sandbox %s: %w", sandboxName, err)
	}
	return nil
}

// HasTombstone returns the ownership record for a removed sandbox, or nil when
// none exists.
func HasTombstone(sandboxName string) (*tombstoneRecord, error) {
	data, err := os.ReadFile(tombstonePath(sandboxName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read tombstone for sandbox %s: %w", sandboxName, err)
	}
	var record tombstoneRecord
	if err := jsonUnmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("failed to parse tombstone for sandbox %s: %w", sandboxName, err)
	}
	return &record, nil
}

// RemoveTombstone drops an ownership record, used when a sandbox with the same
// name is recreated by cloma.
func RemoveTombstone(sandboxName string) error {
	if err := os.Remove(tombstonePath(sandboxName)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove tombstone for sandbox %s: %w", sandboxName, err)
	}
	return nil
}

// GetStoredWorkspace returns the workspace path recorded for a sandbox name.
// Returns "" and nil when no record exists.
func GetStoredWorkspace(sandboxName string) (string, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return "", err
	}
	return meta.Workspace, nil
}

// StoreNetworkPolicy records the effective network policy for a sandbox
// name, preserving the other metadata fields. It overwrites any previously
// recorded policy — the registry always reflects the last launch.
func StoreNetworkPolicy(sandboxName string, policy *NetworkPolicy) error {
	meta, err := readMeta(sandboxName)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	meta.NetworkPolicy = policy
	return writeMeta(sandboxName, meta)
}

// GetStoredNetworkPolicy returns the effective network policy recorded for a
// sandbox name. Returns nil and nil when no record exists or no policy was
// recorded (e.g. the sandbox predates network policies).
func GetStoredNetworkPolicy(sandboxName string) (*NetworkPolicy, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return nil, err
	}
	return meta.NetworkPolicy, nil
}

// StoreTemplate records the template layer for a sandbox name, preserving the
// other metadata fields. Passing nil clears the record.
func StoreTemplate(sandboxName string, info *TemplateInfo) error {
	meta, err := readMeta(sandboxName)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	meta.Template = info
	return writeMeta(sandboxName, meta)
}

// GetStoredTemplate returns the template recorded for a sandbox name. Returns
// nil and nil when no record exists or the sandbox has no template.
func GetStoredTemplate(sandboxName string) (*TemplateInfo, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return nil, err
	}
	return meta.Template, nil
}

// GetStoredPorts returns the published port mappings recorded for a sandbox.
func GetStoredPorts(sandboxName string) ([]PublishedPort, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return nil, err
	}
	return meta.Ports, nil
}

// StorePorts replaces the published port list for a sandbox, preserving the
// other metadata fields.
func StorePorts(sandboxName string, ports []PublishedPort) error {
	meta, err := readMeta(sandboxName)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	meta.Ports = ports
	return writeMeta(sandboxName, meta)
}

// AddStoredPort records a published port, replacing an existing mapping for
// the same host/sandbox/protocol tuple.
func AddStoredPort(sandboxName string, port PublishedPort) error {
	meta, err := readMeta(sandboxName)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	replaced := false
	for i := range meta.Ports {
		p := meta.Ports[i]
		if p.HostPort == port.HostPort && p.SandboxPort == port.SandboxPort && p.Protocol == port.Protocol {
			meta.Ports[i] = port
			replaced = true
			break
		}
	}
	if !replaced {
		meta.Ports = append(meta.Ports, port)
	}
	return writeMeta(sandboxName, meta)
}

// RemoveStoredPort drops a published port mapping from the registry. It is a
// no-op when the mapping is not recorded.
func RemoveStoredPort(sandboxName string, hostPort, sandboxPort int, protocol string) error {
	meta, err := readMeta(sandboxName)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	kept := meta.Ports[:0]
	for _, p := range meta.Ports {
		if p.HostPort == hostPort && p.SandboxPort == sandboxPort && p.Protocol == protocol {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		meta.Ports = nil
	} else {
		meta.Ports = append([]PublishedPort(nil), kept...)
	}
	return writeMeta(sandboxName, meta)
}

// RunConfig is the launch configuration recorded for a sandbox. It lets
// `cloma run --name <sandbox>` resume with the same agent/model/port/flags
// instead of requiring them to be repeated on every launch.
type RunConfig struct {
	Model      string `json:"model,omitempty"`
	Agent      string `json:"agent,omitempty"`
	OllamaPort int    `json:"ollama_port,omitempty"`
	Flags      string `json:"flags,omitempty"`
}

// GetRunConfig returns the launch parameters recorded for a sandbox. Empty
// fields mean none were recorded (for example a sandbox created before these
// parameters were persisted).
func GetRunConfig(sandboxName string) (RunConfig, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return RunConfig{}, err
	}
	return RunConfig{
		Model:      meta.Model,
		Agent:      meta.Agent,
		OllamaPort: meta.OllamaPort,
		Flags:      meta.LaunchFlags,
	}, nil
}

// StoreRunConfig records the effective launch parameters for a sandbox,
// preserving every other metadata field. Callers pass the resolved values they
// actually launched with; an empty Flags clears previously recorded flags.
func StoreRunConfig(sandboxName string, cfg RunConfig) error {
	meta, err := readMeta(sandboxName)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	meta.Model = cfg.Model
	meta.Agent = cfg.Agent
	meta.OllamaPort = cfg.OllamaPort
	meta.LaunchFlags = cfg.Flags
	return writeMeta(sandboxName, meta)
}

// GetStoredAgent returns the agent recorded for a sandbox name.
// Returns "" and nil when no record exists or the agent was not recorded.
func GetStoredAgent(sandboxName string) (string, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return "", err
	}
	return meta.Agent, nil
}

// GetCreationTime returns the creation time recorded for a sandbox name.
// When the recorded time is zero (e.g. an old plain-text registry entry), it
// falls back to the registry file's modification time. Returns the zero time
// and nil when no record exists.
func GetCreationTime(sandboxName string) (time.Time, error) {
	meta, err := GetMetadata(sandboxName)
	if err != nil {
		return time.Time{}, err
	}
	if !meta.Created.IsZero() {
		return meta.Created, nil
	}
	// Fall back to the file modification time for legacy entries.
	info, err := os.Stat(registryPath(sandboxName))
	if err != nil {
		return time.Time{}, nil
	}
	return info.ModTime(), nil
}

// GetMetadata returns the full metadata record for a sandbox name.
func GetMetadata(sandboxName string) (sandboxMeta, error) {
	data, err := os.ReadFile(registryPath(sandboxName))
	if err != nil {
		if os.IsNotExist(err) {
			return sandboxMeta{}, nil
		}
		return sandboxMeta{}, fmt.Errorf("failed to read metadata for sandbox %s: %w", sandboxName, err)
	}
	return readMetaBytes(data)
}

// readMeta reads the metadata for a sandbox name without returning errors for
// missing files (returns an empty meta).
func readMeta(sandboxName string) (sandboxMeta, error) {
	data, err := os.ReadFile(registryPath(sandboxName))
	if err != nil {
		return sandboxMeta{}, err
	}
	return readMetaBytes(data)
}

// readMetaBytes parses a registry file. It first tries JSON; if that fails it
// treats the contents as a legacy plain-text workspace path.
func readMetaBytes(data []byte) (sandboxMeta, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		var meta sandboxMeta
		if err := jsonUnmarshal(trimmed, &meta); err == nil {
			return meta, nil
		}
	}
	// Legacy plain-text format: the whole file is the workspace path.
	return sandboxMeta{Workspace: strings.TrimSpace(string(data))}, nil
}

// RemoveStoredWorkspace deletes the workspace record for a sandbox name.
// It is a no-op when the record does not exist.
func RemoveStoredWorkspace(sandboxName string) error {
	path := registryPath(sandboxName)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove workspace record for sandbox %s: %w", sandboxName, err)
	}
	return nil
}

// FindByWorkspace searches the sandbox registry for a sandbox whose stored
// workspace path matches the given path. This is used as a fallback when a
// command derives a sandbox name from the workspace directory but no sandbox
// with that name exists — which happens when the sandbox was created with
// --name (a label-based name without a path hash), or renamed with
// `cloma rename`.
//
// Returns the sandbox name and nil if a match is found, or "" and nil if no
// match exists. When several sandboxes record the same workspace, the first
// name in registry (lexicographic) order is returned; callers that need an
// unambiguous choice should use FindUniqueByWorkspace.
func FindByWorkspace(workspace string) (string, error) {
	names, err := findWorkspaceMatches(workspace)
	if err != nil || len(names) == 0 {
		return "", err
	}
	return names[0], nil
}

// FindUniqueByWorkspace is like FindByWorkspace, but returns "" when more than
// one sandbox records the same workspace. It is the safe fallback for commands
// that would otherwise silently pick one of several named instances sharing a
// folder (for example after renaming a path-derived sandbox).
func FindUniqueByWorkspace(workspace string) (string, error) {
	names, err := findWorkspaceMatches(workspace)
	if err != nil || len(names) != 1 {
		return "", err
	}
	return names[0], nil
}

// findWorkspaceMatches returns every cloma-managed sandbox whose recorded
// workspace equals workspace, in registry (lexicographic) order.
func findWorkspaceMatches(workspace string) ([]string, error) {
	dir := filepath.Dir(registryPath("dummy"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read sandbox registry: %w", err)
	}

	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "cloma-") {
			continue
		}
		stored, err := GetStoredWorkspace(name)
		if err != nil {
			continue // skip unreadable entries
		}
		if stored == workspace {
			names = append(names, name)
		}
	}
	return names, nil
}
