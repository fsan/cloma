package netmon

import (
	"fmt"
	"sort"
	"time"
)

// Tracker turns successive observations into flows and a stream of events. It
// is not safe for concurrent use; the Observer applies observations from a
// single goroutine.
type Tracker struct {
	sandboxes map[string]*sandboxTrack
}

type sandboxTrack struct {
	flows          map[string]Flow
	hosts          map[string]HostEntry
	baselineFlows  bool
	baselinePolicy bool
	stopped        bool
}

// NewTracker returns an empty Tracker.
func NewTracker() *Tracker {
	return &Tracker{sandboxes: make(map[string]*sandboxTrack)}
}

func (t *Tracker) state(name string) *sandboxTrack {
	st, ok := t.sandboxes[name]
	if !ok {
		st = &sandboxTrack{
			flows: make(map[string]Flow),
			hosts: make(map[string]HostEntry),
		}
		t.sandboxes[name] = st
	}
	return st
}

// ApplySnapshot diffs a snapshot against the previous one for the sandbox and
// returns the current flows plus the events this observation produced.
func (t *Tracker) ApplySnapshot(sandboxName string, snapshot Snapshot, now time.Time) ([]Flow, []Event) {
	st := t.state(sandboxName)
	st.stopped = false

	listeners := listenerPorts(snapshot.Sockets)
	current := make(map[string]Flow, len(snapshot.Sockets))
	flows := make([]Flow, 0, len(snapshot.Sockets))

	for _, sock := range snapshot.Sockets {
		flow := flowFromSocket(sandboxName, sock, listeners, snapshot.Gateway, now)
		if prev, ok := st.flows[flow.ID]; ok {
			flow.FirstSeen = prev.FirstSeen
		}
		current[flow.ID] = flow
		flows = append(flows, flow)
	}

	sortFlows(flows)

	keys := sortedFlowKeys(current)
	var events []Event

	if !st.baselineFlows {
		st.baselineFlows = true
		connections, listening := countFlows(flows)
		events = append(events, Event{
			Time:    now,
			Kind:    KindSnapshot,
			Sandbox: sandboxName,
			Message: fmt.Sprintf("%d connection(s), %d listener(s) via %s", connections, listening, snapshotSourceLabel(snapshot)),
		})
		for _, key := range keys {
			flow := current[key]
			events = append(events, flowEvent(now, openKind(flow), flow))
		}
		st.flows = current
		return flows, events
	}

	// New sockets since the previous observation.
	for _, key := range keys {
		flow := current[key]
		prev, existed := st.flows[key]
		if !existed {
			events = append(events, flowEvent(now, openKind(flow), flow))
			continue
		}
		if prev.State != flow.State {
			events = append(events, Event{
				Time:    now,
				Kind:    KindState,
				Sandbox: sandboxName,
				Flow:    flowPtr(flow),
				Message: prev.State + " -> " + flow.State,
			})
		}
	}

	// Sockets that disappeared since the previous observation.
	for _, key := range sortedFlowKeys(st.flows) {
		if _, ok := current[key]; ok {
			continue
		}
		prev := st.flows[key]
		prev.LastSeen = previousTime(prev.LastSeen, now)
		events = append(events, flowEvent(now, KindClose, prev))
	}

	st.flows = current
	return flows, events
}

// ApplyPolicy diffs a policy log against the previous one for the sandbox and
// returns the current host entries plus any new/changed-host events.
func (t *Tracker) ApplyPolicy(sandboxName string, log *PolicyLog, now time.Time) ([]HostEntry, []Event) {
	st := t.state(sandboxName)
	current := make(map[string]HostEntry)
	entries := make([]HostEntry, 0, len(log.Entries))
	var hostEvents []Event

	for _, entry := range log.Entries {
		entry.Sandbox = sandboxName
		key := entry.Key()
		prev, existed := st.hosts[key]
		if existed && entry.Count < prev.Count {
			// The proxy's counters were reset (daemon restart); treat the
			// entry as new for the purpose of live events.
			existed = false
		}

		current[key] = entry
		entries = append(entries, entry)

		if !st.baselinePolicy {
			continue
		}
		live := entry
		switch {
		case !existed:
			live.Delta = entry.Count
			hostEvents = append(hostEvents, hostEvent(now, entry.Verdict, live))
		case entry.Count > prev.Count:
			live.Delta = entry.Count - prev.Count
			hostEvents = append(hostEvents, hostEvent(now, entry.Verdict, live))
		}
	}

	var events []Event
	if !st.baselinePolicy {
		st.baselinePolicy = true
		allowed, blocked := countHosts(entries)
		if len(entries) > 0 {
			events = append(events, Event{
				Time:    now,
				Kind:    KindSnapshot,
				Sandbox: sandboxName,
				Message: fmt.Sprintf("policy log: %d allowed host(s), %d blocked host(s)", allowed, blocked),
			})
		}
	}
	events = append(events, hostEvents...)
	st.hosts = current

	sortHosts(entries)
	return entries, events
}

// StopSandbox records that a sandbox is no longer running and emits close
// events for every flow that was active.
func (t *Tracker) StopSandbox(sandboxName string, now time.Time) []Event {
	st, ok := t.sandboxes[sandboxName]
	if !ok || st.stopped {
		return nil
	}
	st.stopped = true
	st.baselineFlows = false

	events := make([]Event, 0, len(st.flows))
	for _, key := range sortedFlowKeys(st.flows) {
		flow := st.flows[key]
		flow.LastSeen = previousTime(flow.LastSeen, now)
		ev := flowEvent(now, KindClose, flow)
		ev.Message = "sandbox stopped"
		events = append(events, ev)
	}
	st.flows = make(map[string]Flow)
	return events
}

// Forget drops all state for a sandbox that no longer exists.
func (t *Tracker) Forget(sandboxName string) {
	delete(t.sandboxes, sandboxName)
}

// openKind selects the event kind for a newly observed socket.
func openKind(flow Flow) Kind {
	switch flow.Direction {
	case DirectionListen:
		return KindListen
	case DirectionInbound:
		return KindAccept
	default:
		return KindOpen
	}
}

func flowEvent(now time.Time, kind Kind, flow Flow) Event {
	return Event{Time: now, Kind: kind, Sandbox: flow.Sandbox, Flow: flowPtr(flow)}
}

func hostEvent(now time.Time, verdict Verdict, entry HostEntry) Event {
	kind := KindHostAllowed
	if verdict == VerdictBlocked {
		kind = KindHostBlocked
	}
	return Event{Time: now, Kind: kind, Sandbox: entry.Sandbox, Host: hostPtr(entry)}
}

func flowPtr(f Flow) *Flow           { return &f }
func hostPtr(h HostEntry) *HostEntry { return &h }

// previousTime keeps the last time the flow was actually observed when a
// close event is emitted, without going backwards in the event stream.
func previousTime(last, now time.Time) time.Time {
	if last.IsZero() || last.After(now) {
		return now
	}
	return last
}

func sortedFlowKeys(flows map[string]Flow) []string {
	keys := make([]string, 0, len(flows))
	for key := range flows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func sortFlows(flows []Flow) {
	sort.SliceStable(flows, func(i, j int) bool {
		a, b := flows[i], flows[j]
		if a.Sandbox != b.Sandbox {
			return a.Sandbox < b.Sandbox
		}
		if a.Direction != b.Direction {
			return directionRank(a.Direction) < directionRank(b.Direction)
		}
		if a.Local.String() != b.Local.String() {
			return a.Local.String() < b.Local.String()
		}
		return a.Remote.String() < b.Remote.String()
	})
}

func directionRank(d Direction) int {
	switch d {
	case DirectionInbound:
		return 0
	case DirectionListen:
		return 1
	case DirectionOutbound:
		return 2
	default:
		return 3
	}
}

func sortHosts(entries []HostEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Verdict != entries[j].Verdict {
			return entries[i].Verdict == VerdictBlocked
		}
		return entries[i].Host < entries[j].Host
	})
}

func countFlows(flows []Flow) (connections, listening int) {
	for _, flow := range flows {
		if flow.Direction == DirectionListen {
			listening++
		} else {
			connections++
		}
	}
	return connections, listening
}

func countHosts(entries []HostEntry) (allowed, blocked int) {
	for _, entry := range entries {
		if entry.Verdict == VerdictBlocked {
			blocked++
		} else {
			allowed++
		}
	}
	return allowed, blocked
}

func snapshotSourceLabel(snapshot Snapshot) string {
	if snapshot.Source == "" {
		return "unknown source"
	}
	return snapshot.Source
}
