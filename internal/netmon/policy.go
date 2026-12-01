package netmon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/fsan/cloma/internal/sandbox"
)

// ErrPolicyUnsupported is returned when the installed sandbox backend has no
// network policy log (the legacy `docker sandbox` plugin has none).
var ErrPolicyUnsupported = errors.New("network policy log is not supported by the installed sandbox CLI")

// PolicyLog is the parsed form of `sbx policy log --json` for one sandbox.
type PolicyLog struct {
	UpdatedAt time.Time   `json:"updated_at"`
	Entries   []HostEntry `json:"entries"`
}

// policyJSON is the document printed by `sbx policy log --json`. Newer sbx
// builds use allowed/blocked; older ones used allowed_hosts/blocked_hosts.
type policyJSON struct {
	UpdatedAt    flexTime      `json:"updated_at"`
	Allowed      []policyEntry `json:"allowed"`
	Blocked      []policyEntry `json:"blocked"`
	AllowedHosts []policyEntry `json:"allowed_hosts"`
	BlockedHosts []policyEntry `json:"blocked_hosts"`
}

// policyEntry is one host in the policy log.
type policyEntry struct {
	SandboxID string   `json:"sandbox_id"`
	Host      string   `json:"host"`
	ProxyType string   `json:"proxy_type"`
	Rule      string   `json:"rule"`
	Reason    string   `json:"reason"`
	Count     int64    `json:"count"`
	FirstSeen flexTime `json:"first_seen"`
	LastSeen  flexTime `json:"last_seen"`
}

// flexTime accepts RFC 3339 strings, a plain SQL-style timestamp, a Unix
// timestamp (seconds or milliseconds), or null. Unknown values are left zero
// rather than failing the whole log, so one odd field does not hide traffic.
type flexTime struct{ time.Time }

// UnmarshalJSON implements json.Unmarshaler.
func (t *flexTime) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}

	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		s = strings.TrimSpace(s)
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05",
			"2006-01-02T15:04:05",
		} {
			if ts, err := time.Parse(layout, s); err == nil {
				t.Time = ts
				return nil
			}
		}
		return nil
	}

	var n int64
	if err := json.Unmarshal(data, &n); err == nil {
		if n > 1e12 {
			t.Time = time.UnixMilli(n)
		} else {
			t.Time = time.Unix(n, 0)
		}
	}
	return nil
}

// parsePolicyLog decodes the output of `sbx policy log --json`, tolerating a
// daemon banner printed before the JSON document.
func parsePolicyLog(data []byte, sandboxName string) (*PolicyLog, error) {
	var doc policyJSON
	if err := json.Unmarshal(data, &doc); err != nil {
		start := bytes.IndexByte(data, '{')
		if start < 0 {
			return nil, fmt.Errorf("failed to parse sandbox policy log: no JSON document found in %q", strings.TrimSpace(string(data)))
		}
		if err := json.Unmarshal(data[start:], &doc); err != nil {
			return nil, fmt.Errorf("failed to parse sandbox policy log: %w", err)
		}
	}

	log := &PolicyLog{UpdatedAt: doc.UpdatedAt.Time}
	allowed := append(doc.Allowed, doc.AllowedHosts...)
	blocked := append(doc.Blocked, doc.BlockedHosts...)

	add := func(entries []policyEntry, verdict Verdict) {
		for _, e := range entries {
			host := strings.TrimSpace(e.Host)
			if host == "" {
				continue
			}
			name := sandboxName
			if name == "" {
				name = e.SandboxID
			}
			log.Entries = append(log.Entries, HostEntry{
				Sandbox:   name,
				Host:      host,
				Verdict:   verdict,
				ProxyType: e.ProxyType,
				Rule:      e.Rule,
				Reason:    e.Reason,
				Count:     e.Count,
				FirstSeen: timePtr(e.FirstSeen.Time),
				LastSeen:  timePtr(e.LastSeen.Time),
			})
		}
	}
	add(allowed, VerdictAllowed)
	add(blocked, VerdictBlocked)

	sort.SliceStable(log.Entries, func(i, j int) bool {
		if log.Entries[i].Verdict != log.Entries[j].Verdict {
			return log.Entries[i].Verdict == VerdictAllowed
		}
		return log.Entries[i].Host < log.Entries[j].Host
	})
	return log, nil
}

// timePtr returns a pointer to t, or nil for a zero time so the field is
// omitted from JSON output.
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// fetchPolicyLog runs `sbx policy log <sandbox> --json` on the host. It returns
// ErrPolicyUnsupported when the backend or the installed sbx version does not
// provide the command.
func fetchPolicyLog(ctx context.Context, sandboxName string) (*PolicyLog, error) {
	backend := sandbox.DetectBackend()
	if !backend.IsSBX() {
		return nil, ErrPolicyUnsupported
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	variants := [][]string{
		{"policy", "log", sandboxName, "--json", "--limit", "0"},
		{"policy", "log", sandboxName, "--json"},
	}

	var lastErr error
	for _, args := range variants {
		cmd := exec.CommandContext(ctx, backend.Binary, backend.Args(args...)...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Run(); err != nil {
			output := append(stdout.Bytes(), stderr.Bytes()...)
			if isUnknownPolicyFlag(output) {
				lastErr = err
				continue
			}
			if isUnknownPolicyCommand(output) {
				return nil, ErrPolicyUnsupported
			}
			return nil, sandbox.CommandError("failed to read the sandbox network policy log", err, output)
		}
		return parsePolicyLog(stdout.Bytes(), sandboxName)
	}

	if lastErr != nil {
		return nil, ErrPolicyUnsupported
	}
	return nil, ErrPolicyUnsupported
}

// isUnknownPolicyFlag reports whether the sbx CLI rejected one of the flags
// used for structured policy output (usually an older sbx release).
func isUnknownPolicyFlag(output []byte) bool {
	lower := strings.ToLower(string(output))
	return strings.Contains(lower, "unknown flag") ||
		strings.Contains(lower, "unknown shorthand") ||
		strings.Contains(lower, "flag provided but not defined")
}

// isUnknownPolicyCommand reports whether the installed sbx release predates
// the `policy log` command.
func isUnknownPolicyCommand(output []byte) bool {
	lower := strings.ToLower(string(output))
	return strings.Contains(lower, "unknown command") ||
		strings.Contains(lower, "no such command") ||
		strings.Contains(lower, "unrecognized command")
}
