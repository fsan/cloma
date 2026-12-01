// Package netmon implements cloma's network inspection layer.
//
// It observes sandbox traffic from two independent sources:
//
//   - Live sockets inside each sandbox (via `sbx exec` as root: `ss`, with a
//     /proc/net fallback), which gives per-connection direction, local and
//     peer endpoints, owning process, socket state and byte counters.
//   - The sandbox proxy's policy log (`sbx policy log --json`), which gives the
//     external hosts each sandbox contacted, whether the proxy allowed or
//     blocked the request, the matching rule and the request count.
//
// Observations are normalised into Flows and HostEntry records, turned into a
// stream of Events by the Tracker, and served by the HTTP API (with an
// embedded web UI and SSE stream) and by the `cloma net watch` console.
package netmon

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Direction classifies a socket relative to the sandbox.
type Direction string

const (
	// DirectionInbound is an accepted connection into a sandbox listener.
	DirectionInbound Direction = "inbound"
	// DirectionOutbound is a connection initiated by the sandbox.
	DirectionOutbound Direction = "outbound"
	// DirectionListen is a listening socket (inbound surface).
	DirectionListen Direction = "listen"
	// DirectionLoopback is a loopback-to-loopback connection inside the
	// sandbox (for example the Ollama relay).
	DirectionLoopback Direction = "loopback"
)

// Kind identifies an event in the inspection stream.
type Kind string

const (
	// KindSnapshot is emitted once per sandbox with the initial state.
	KindSnapshot Kind = "snapshot"
	// KindOpen is emitted when an outbound (or non-listening) socket appears.
	KindOpen Kind = "flow.open"
	// KindAccept is emitted when a listener accepts a connection.
	KindAccept Kind = "flow.accept"
	// KindListen is emitted when a listening socket appears.
	KindListen Kind = "flow.listen"
	// KindState is emitted when an existing socket changes state.
	KindState Kind = "flow.state"
	// KindClose is emitted when a socket disappears.
	KindClose Kind = "flow.close"
	// KindHostAllowed is emitted when the proxy reports an allowed host.
	KindHostAllowed Kind = "host.allowed"
	// KindHostBlocked is emitted when the proxy reports a blocked host.
	KindHostBlocked Kind = "host.blocked"
	// KindError reports a failed observation (sandbox CLI, exec, parse).
	KindError Kind = "error"
	// KindWarning reports a degraded but non-fatal condition.
	KindWarning Kind = "warning"
)

// Verdict is the proxy decision recorded for a host.
type Verdict string

const (
	VerdictAllowed Verdict = "allowed"
	VerdictBlocked Verdict = "blocked"
)

// Endpoint is one side of a connection.
type Endpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// String renders an endpoint, bracketing IPv6 addresses and using "*" for an
// unspecified port.
func (e Endpoint) String() string {
	host := e.Host
	if host == "" {
		host = "*"
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	if e.Port == 0 {
		return host + ":*"
	}
	return host + ":" + strconv.Itoa(e.Port)
}

// IsUnspecified reports whether the endpoint is a wildcard (0.0.0.0, ::, *).
func (e Endpoint) IsUnspecified() bool {
	return e.Host == "" || e.Host == "0.0.0.0" || e.Host == "::" || e.Host == "*"
}

// IsLoopback reports whether the address is a loopback address.
func (e Endpoint) IsLoopback() bool {
	if e.Host == "localhost" {
		return true
	}
	ip := net.ParseIP(e.Host)
	return ip != nil && ip.IsLoopback()
}

// Socket is one raw observation of a socket inside a sandbox.
type Socket struct {
	Protocol  string // "tcp" or "udp"
	State     string // ss-style state: ESTAB, LISTEN, UNCONN, ...
	Local     Endpoint
	Remote    Endpoint
	PID       int
	Process   string
	UID       int
	Inode     string
	BytesSent uint64
	BytesRecv uint64
}

// Family returns "ipv4" or "ipv6" for the socket's local address.
func (s Socket) Family() string {
	if strings.Contains(s.Local.Host, ":") || strings.Contains(s.Remote.Host, ":") {
		return "ipv6"
	}
	return "ipv4"
}

// Key returns a stable identity for diffing successive snapshots. The inode is
// preferred when available because a 4-tuple can be reused across short-lived
// connections; the address tuple is the fallback.
func (s Socket) Key() string {
	if s.Inode != "" && s.Inode != "0" {
		return s.Protocol + "|" + s.Inode
	}
	return s.Protocol + "|" + s.Local.String() + "|" + s.Remote.String()
}

// Flow is a normalised, display-ready connection.
type Flow struct {
	ID        string    `json:"id"`
	Sandbox   string    `json:"sandbox"`
	Direction Direction `json:"direction"`
	Protocol  string    `json:"protocol"`
	Family    string    `json:"family"`
	State     string    `json:"state"`
	Local     Endpoint  `json:"local"`
	Remote    Endpoint  `json:"remote"`
	Process   string    `json:"process,omitempty"`
	PID       int       `json:"pid,omitempty"`
	UID       int       `json:"uid,omitempty"`
	BytesSent uint64    `json:"bytes_sent"`
	BytesRecv uint64    `json:"bytes_received"`
	Service   string    `json:"service,omitempty"`
	Host      string    `json:"host,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
	LastSeen  time.Time `json:"last_seen"`
}

// Key returns the flow's socket identity.
func (f Flow) Key() string { return f.ID }

// HostEntry is one host recorded in the sandbox proxy's policy log.
type HostEntry struct {
	Sandbox   string     `json:"sandbox"`
	Host      string     `json:"host"`
	Verdict   Verdict    `json:"verdict"`
	ProxyType string     `json:"proxy_type,omitempty"`
	Rule      string     `json:"rule,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Count     int64      `json:"count"`
	FirstSeen *time.Time `json:"first_seen,omitempty"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`

	// Delta is the increase in Count observed in this event. It is only set
	// on live events, not on stored entries.
	Delta int64 `json:"delta,omitempty"`
}

// Key returns the identity of a policy log entry.
func (h HostEntry) Key() string {
	return string(h.Verdict) + "|" + h.Host + "|" + h.ProxyType + "|" + h.Rule
}

// Event is one item in the inspection stream.
type Event struct {
	Seq     uint64     `json:"seq"`
	Time    time.Time  `json:"time"`
	Kind    Kind       `json:"kind"`
	Sandbox string     `json:"sandbox,omitempty"`
	Flow    *Flow      `json:"flow,omitempty"`
	Host    *HostEntry `json:"host,omitempty"`
	Message string     `json:"message,omitempty"`
}

// SandboxStatus is the discovery view of a sandbox the inspector observes.
type SandboxStatus struct {
	Name   string
	Status string
	Agent  string
}

// Snapshot is one raw observation of a sandbox's network state.
type Snapshot struct {
	// Sockets are the sockets parsed from `ss` or /proc/net.
	Sockets []Socket
	// Gateway is the sandbox's default gateway address, used to label
	// traffic to the host (reachable as host.docker.internal).
	Gateway string
	// Source is "ss", "proc", or "empty" for diagnostics.
	Source string
}

// Filter selects events, flows and hosts for a caller.
type Filter struct {
	Sandboxes  map[string]bool
	Directions map[Direction]bool
	Kinds      map[Kind]bool
	Verdicts   map[Verdict]bool
	Query      string
}

// MatchesSandbox reports whether the sandbox passes the filter.
func (f Filter) MatchesSandbox(name string) bool {
	if len(f.Sandboxes) == 0 {
		return true
	}
	return f.Sandboxes[name]
}

// MatchesFlow reports whether the flow passes the direction and query filters.
func (f Filter) MatchesFlow(flow Flow) bool {
	if !f.MatchesSandbox(flow.Sandbox) {
		return false
	}
	if len(f.Directions) > 0 && !f.Directions[flow.Direction] {
		return false
	}
	return f.matchesQuery(flow.SearchText())
}

// MatchesEvent reports whether the event passes every filter.
func (f Filter) MatchesEvent(ev Event) bool {
	if !f.MatchesSandbox(ev.Sandbox) {
		return false
	}
	if len(f.Kinds) > 0 && !f.Kinds[ev.Kind] {
		return false
	}
	if ev.Flow != nil && !f.MatchesFlow(*ev.Flow) {
		return false
	}
	if ev.Host != nil {
		if len(f.Verdicts) > 0 && !f.Verdicts[ev.Host.Verdict] {
			return false
		}
		if !f.matchesQuery(ev.Host.SearchText()) {
			return false
		}
	}
	if ev.Flow == nil && ev.Host == nil && f.Query != "" {
		return f.matchesQuery(ev.Message)
	}
	return true
}

// MatchesHost reports whether a host entry passes the filter.
func (f Filter) MatchesHost(h HostEntry) bool {
	if !f.MatchesSandbox(h.Sandbox) {
		return false
	}
	if len(f.Verdicts) > 0 && !f.Verdicts[h.Verdict] {
		return false
	}
	return f.matchesQuery(h.SearchText())
}

func (f Filter) matchesQuery(text string) bool {
	if f.Query == "" {
		return true
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(f.Query))
}

// SearchText is the text a filter query is matched against for a flow.
func (f Flow) SearchText() string {
	return strings.Join([]string{
		f.Sandbox, f.Protocol, string(f.Direction), f.State,
		f.Local.String(), f.Remote.String(), f.Process, f.Service, f.Host,
	}, " ")
}

// SearchText is the text a filter query is matched against for a host entry.
func (h HostEntry) SearchText() string {
	return strings.Join([]string{
		h.Sandbox, h.Host, string(h.Verdict), h.ProxyType, h.Rule, h.Reason,
	}, " ")
}

// SandboxSummary is the per-sandbox aggregate exposed by the API.
type SandboxSummary struct {
	Name          string `json:"name"`
	Status        string `json:"status"`
	Agent         string `json:"agent,omitempty"`
	Connections   int    `json:"connections"`
	Listeners     int    `json:"listeners"`
	Inbound       int    `json:"inbound"`
	Outbound      int    `json:"outbound"`
	AllowedHosts  int    `json:"allowed_hosts"`
	BlockedHosts  int    `json:"blocked_hosts"`
	BytesSent     uint64 `json:"bytes_sent"`
	BytesReceived uint64 `json:"bytes_received"`

	LastSnapshot time.Time `json:"last_snapshot,omitempty"`
	Error        string    `json:"error,omitempty"`
	// PolicySupported reports whether the proxy policy log is available
	// (the standalone sbx CLI; the legacy docker sandbox plugin has none).
	PolicySupported bool `json:"policy_supported"`
}

// DirectionLabel renders a direction as a compact uppercase tag.
func DirectionLabel(d Direction) string {
	switch d {
	case DirectionInbound:
		return "IN"
	case DirectionOutbound:
		return "OUT"
	case DirectionListen:
		return "LISTEN"
	case DirectionLoopback:
		return "LOOP"
	default:
		return strings.ToUpper(string(d))
	}
}

// serviceForPort maps common ports to a short service name.
func serviceForPort(port int) string {
	switch port {
	case 22:
		return "ssh"
	case 53:
		return "dns"
	case 80:
		return "http"
	case 443:
		return "https"
	case 3080:
		return "dsh"
	case 11434:
		return "ollama"
	case 18999:
		return "ollama-relay"
	default:
		return ""
	}
}

// FormatBytes renders a byte count in a compact human-readable form.
func FormatBytes(n uint64) string {
	const unit = 1000
	if n < unit {
		return strconv.FormatUint(n, 10) + "B"
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	units := []string{"kB", "MB", "GB", "TB"}
	value := float64(n) / float64(div)
	if value >= 100 {
		return fmt.Sprintf("%.0f%s", value, units[exp])
	}
	return fmt.Sprintf("%.1f%s", value, units[exp])
}
