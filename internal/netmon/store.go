package netmon

import (
	"sort"
	"sync"
	"time"
)

// DefaultMaxEvents is the number of events retained in memory for the API's
// event history and for EventSource reconnects.
const DefaultMaxEvents = 10000

const subscriberBuffer = 256

// Store holds the current observation of every sandbox plus a bounded ring of
// recent events, and fans events out to subscribers (the SSE API and the CLI).
type Store struct {
	mu        sync.RWMutex
	sandboxes map[string]*sandboxState
	events    []Event
	maxEvents int
	seq       uint64
	subs      map[uint64]*subscriber
	nextSubID uint64
}

type sandboxState struct {
	name            string
	status          string
	agent           string
	flows           map[string]Flow
	hosts           map[string]HostEntry
	lastSnapshot    time.Time
	err             string
	policySupported bool
}

type subscriber struct {
	ch     chan Event
	filter Filter
}

// NewStore returns an empty Store retaining maxEvents events (0 uses the
// default).
func NewStore(maxEvents int) *Store {
	if maxEvents <= 0 {
		maxEvents = DefaultMaxEvents
	}
	return &Store{
		sandboxes: make(map[string]*sandboxState),
		maxEvents: maxEvents,
		subs:      make(map[uint64]*subscriber),
	}
}

func (s *Store) state(name string) *sandboxState {
	st, ok := s.sandboxes[name]
	if !ok {
		st = &sandboxState{
			name:  name,
			flows: make(map[string]Flow),
			hosts: make(map[string]HostEntry),
		}
		s.sandboxes[name] = st
	}
	return st
}

// SetSandbox creates or updates a sandbox's discovery metadata.
func (s *Store) SetSandbox(status SandboxStatus) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(status.Name)
	st.status = status.Status
	if status.Agent != "" {
		st.agent = status.Agent
	}
}

// RemoveSandbox drops a sandbox that no longer exists.
func (s *Store) RemoveSandbox(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sandboxes, name)
}

// SetFlows replaces the active flows for a sandbox.
func (s *Store) SetFlows(name string, flows []Flow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(name)
	st.flows = make(map[string]Flow, len(flows))
	for _, flow := range flows {
		st.flows[flow.ID] = flow
	}
	st.lastSnapshot = time.Now()
	st.err = ""
}

// ClearFlows drops a sandbox's active flows without changing its last
// snapshot time or error (used when the sandbox is stopped).
func (s *Store) ClearFlows(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state(name).flows = make(map[string]Flow)
}

// SetHosts replaces the policy-log host entries for a sandbox.
func (s *Store) SetHosts(name string, hosts []HostEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state(name)
	st.hosts = make(map[string]HostEntry, len(hosts))
	for _, host := range hosts {
		st.hosts[host.Key()] = host
	}
}

// SetError records the last observation error for a sandbox ("" clears it).
func (s *Store) SetError(name, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state(name).err = message
}

// SetPolicySupported records whether the proxy policy log is usable.
func (s *Store) SetPolicySupported(name string, supported bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state(name).policySupported = supported
}

// Sandboxes returns aggregate summaries sorted by name.
func (s *Store) Sandboxes() []SandboxSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]SandboxSummary, 0, len(s.sandboxes))
	for _, st := range s.sandboxes {
		summary := SandboxSummary{
			Name:            st.name,
			Status:          st.status,
			Agent:           st.agent,
			LastSnapshot:    st.lastSnapshot,
			Error:           st.err,
			PolicySupported: st.policySupported,
		}
		for _, flow := range st.flows {
			if flow.Direction == DirectionListen {
				summary.Listeners++
				continue
			}
			summary.Connections++
			switch flow.Direction {
			case DirectionInbound:
				summary.Inbound++
			case DirectionOutbound:
				summary.Outbound++
			}
			summary.BytesSent += flow.BytesSent
			summary.BytesReceived += flow.BytesRecv
		}
		for _, host := range st.hosts {
			if host.Verdict == VerdictBlocked {
				summary.BlockedHosts++
			} else {
				summary.AllowedHosts++
			}
		}
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Flows returns active flows matching the filter, sorted for display.
func (s *Store) Flows(filter Filter) []Flow {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var flows []Flow
	for _, st := range s.sandboxes {
		for _, flow := range st.flows {
			if filter.MatchesFlow(flow) {
				flows = append(flows, flow)
			}
		}
	}
	sortFlows(flows)
	return flows
}

// Hosts returns policy-log entries matching the filter, blocked first.
func (s *Store) Hosts(filter Filter) []HostEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var hosts []HostEntry
	for _, st := range s.sandboxes {
		for _, host := range st.hosts {
			if filter.MatchesHost(host) {
				hosts = append(hosts, host)
			}
		}
	}
	sortHosts(hosts)
	return hosts
}

// Events returns retained events matching the filter and newer than since,
// keeping the last limit entries (0 means all).
func (s *Store) Events(filter Filter, since uint64, limit int) []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Event, 0)
	for _, ev := range s.events {
		if ev.Seq <= since {
			continue
		}
		if filter.MatchesEvent(ev) {
			out = append(out, ev)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// AddEvents assigns sequence numbers, appends the events to the ring, and
// broadcasts them to subscribers that match. Slow subscribers drop events
// rather than blocking the observer.
func (s *Store) AddEvents(events ...Event) {
	if len(events) == 0 {
		return
	}

	s.mu.Lock()
	now := time.Now()
	for i := range events {
		s.seq++
		events[i].Seq = s.seq
		if events[i].Time.IsZero() {
			events[i].Time = now
		}
		s.events = append(s.events, events[i])
	}
	if over := len(s.events) - s.maxEvents; over > 0 {
		s.events = append([]Event(nil), s.events[over:]...)
	}
	subs := make([]*subscriber, 0, len(s.subs))
	for _, sub := range s.subs {
		subs = append(subs, sub)
	}
	s.mu.Unlock()

	for _, ev := range events {
		for _, sub := range subs {
			if !sub.filter.MatchesEvent(ev) {
				continue
			}
			select {
			case sub.ch <- ev:
			default:
				// The subscriber is not keeping up (for example a paused
				// browser tab); drop the event for it.
			}
		}
	}
}

// Subscribe registers a live event subscriber, replaying up to 500 retained
// events with Seq > since first. The returned cancel function stops delivery;
// it is safe to call once.
func (s *Store) Subscribe(filter Filter, since uint64) (<-chan Event, func()) {
	var replay []Event

	s.mu.Lock()
	for _, ev := range s.events {
		if ev.Seq > since && filter.MatchesEvent(ev) {
			replay = append(replay, ev)
		}
	}
	if len(replay) > 500 {
		replay = replay[len(replay)-500:]
	}

	ch := make(chan Event, len(replay)+subscriberBuffer)
	id := s.nextSubID
	s.nextSubID++
	s.subs[id] = &subscriber{ch: ch, filter: filter}
	// Fill the replay while still holding the lock so no live event can
	// overtake it. The channel capacity covers the replay exactly, so these
	// sends never block.
	for _, ev := range replay {
		ch <- ev
	}
	s.mu.Unlock()

	cancel := func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}
	return ch, cancel
}

// Stats returns the retained event count, sandbox count and subscriber count.
func (s *Store) Stats() (events, sandboxes, subscribers int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.events), len(s.sandboxes), len(s.subs)
}

// LastSeq returns the sequence number of the newest event.
func (s *Store) LastSeq() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.seq
}
