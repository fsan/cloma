package netmon

import (
	"testing"
	"time"
)

func eventKinds(events []Event) map[Kind]int {
	kinds := make(map[Kind]int)
	for _, event := range events {
		kinds[event.Kind]++
	}
	return kinds
}

func TestTrackerFlowLifecycle(t *testing.T) {
	tracker := NewTracker()
	now := time.Unix(1700000000, 0)
	sandbox := "cloma-demo"

	first := Snapshot{
		Gateway: "192.168.0.1",
		Source:  "ss",
		Sockets: []Socket{
			{Protocol: "tcp", State: "LISTEN", Local: Endpoint{Host: "0.0.0.0", Port: 3080}, Inode: "1"},
			{
				Protocol: "tcp", State: "ESTABLISHED", Inode: "2",
				Local:  Endpoint{Host: "192.168.0.10", Port: 52134},
				Remote: Endpoint{Host: "1.2.3.4", Port: 443},
			},
		},
	}

	flows, events := tracker.ApplySnapshot(sandbox, first, now)
	if len(flows) != 2 {
		t.Fatalf("first snapshot returned %d flows, want 2", len(flows))
	}
	kinds := eventKinds(events)
	if kinds[KindSnapshot] != 1 || kinds[KindListen] != 1 || kinds[KindOpen] != 1 {
		t.Fatalf("first snapshot events = %+v, want snapshot+listen+open", kinds)
	}
	if events[0].Kind != KindSnapshot {
		t.Errorf("first event = %q, want snapshot", events[0].Kind)
	}

	// Unchanged snapshot: no new events, FirstSeen preserved.
	later := now.Add(2 * time.Second)
	flows, events = tracker.ApplySnapshot(sandbox, first, later)
	if len(events) != 0 {
		t.Fatalf("unchanged snapshot produced events: %+v", events)
	}
	for _, flow := range flows {
		if !flow.FirstSeen.Equal(now) {
			t.Errorf("flow %s FirstSeen = %v, want %v", flow.ID, flow.FirstSeen, now)
		}
		if !flow.LastSeen.Equal(later) {
			t.Errorf("flow %s LastSeen = %v, want %v", flow.ID, flow.LastSeen, later)
		}
	}

	// Second snapshot: outbound changes state, listener accepts a connection.
	second := Snapshot{
		Gateway: "192.168.0.1",
		Source:  "ss",
		Sockets: []Socket{
			{Protocol: "tcp", State: "LISTEN", Local: Endpoint{Host: "0.0.0.0", Port: 3080}, Inode: "1"},
			{
				Protocol: "tcp", State: "CLOSE_WAIT", Inode: "2",
				Local:  Endpoint{Host: "192.168.0.10", Port: 52134},
				Remote: Endpoint{Host: "1.2.3.4", Port: 443},
			},
			{
				Protocol: "tcp", State: "ESTABLISHED", Inode: "3",
				Local:  Endpoint{Host: "192.168.0.10", Port: 3080},
				Remote: Endpoint{Host: "192.168.0.1", Port: 50122},
			},
		},
	}
	flows, events = tracker.ApplySnapshot(sandbox, second, later.Add(2*time.Second))
	kinds = eventKinds(events)
	if kinds[KindState] != 1 || kinds[KindAccept] != 1 {
		t.Fatalf("second snapshot events = %+v, want one state and one accept", kinds)
	}
	for _, flow := range flows {
		if flow.Local.Port == 3080 && flow.Direction != DirectionListen && flow.Direction != DirectionInbound {
			t.Errorf("flow on listener port has direction %q", flow.Direction)
		}
		if flow.Direction == DirectionInbound && flow.Service != "dsh" {
			t.Errorf("inbound service = %q, want dsh", flow.Service)
		}
	}

	// Empty snapshot closes everything that was active.
	_, events = tracker.ApplySnapshot(sandbox, Snapshot{Source: "ss"}, later.Add(4*time.Second))
	if got := eventKinds(events)[KindClose]; got != 3 {
		t.Fatalf("close events = %d, want 3: %+v", got, events)
	}
}

func TestTrackerStopSandbox(t *testing.T) {
	tracker := NewTracker()
	now := time.Unix(1700000000, 0)
	snapshot := Snapshot{Source: "ss", Sockets: []Socket{
		{Protocol: "tcp", State: "LISTEN", Local: Endpoint{Host: "0.0.0.0", Port: 3080}, Inode: "1"},
		{Protocol: "tcp", State: "ESTABLISHED", Inode: "2",
			Local:  Endpoint{Host: "192.168.0.10", Port: 52134},
			Remote: Endpoint{Host: "1.2.3.4", Port: 443}},
	}}
	tracker.ApplySnapshot("cloma-demo", snapshot, now)

	events := tracker.StopSandbox("cloma-demo", now.Add(time.Second))
	if len(events) != 2 {
		t.Fatalf("StopSandbox events = %d, want 2", len(events))
	}
	for _, event := range events {
		if event.Kind != KindClose {
			t.Errorf("event kind = %q, want close", event.Kind)
		}
		if event.Message != "sandbox stopped" {
			t.Errorf("message = %q, want sandbox stopped", event.Message)
		}
	}

	// Idempotent while stopped.
	if again := tracker.StopSandbox("cloma-demo", now.Add(2*time.Second)); len(again) != 0 {
		t.Fatalf("second StopSandbox produced %d events", len(again))
	}

	// Restarting emits a fresh baseline.
	_, events = tracker.ApplySnapshot("cloma-demo", snapshot, now.Add(3*time.Second))
	if eventKinds(events)[KindSnapshot] != 1 {
		t.Fatalf("restart did not emit a snapshot event: %+v", events)
	}
}

func TestTrackerPolicyDeltas(t *testing.T) {
	tracker := NewTracker()
	now := time.Unix(1700000000, 0)
	sandbox := "cloma-demo"

	base := &PolicyLog{Entries: []HostEntry{{
		Host: "api.anthropic.com", Verdict: VerdictAllowed,
		ProxyType: "forward", Rule: "domain-allowed", Count: 5,
	}}}
	entries, events := tracker.ApplyPolicy(sandbox, base, now)
	if len(entries) != 1 || entries[0].Sandbox != sandbox {
		t.Fatalf("entries = %+v", entries)
	}
	kinds := eventKinds(events)
	if kinds[KindHostAllowed] != 0 {
		t.Fatalf("baseline policy produced host events: %+v", events)
	}
	if kinds[KindSnapshot] != 1 {
		t.Fatalf("baseline policy did not produce a snapshot event: %+v", events)
	}

	grown := &PolicyLog{Entries: []HostEntry{{
		Host: "api.anthropic.com", Verdict: VerdictAllowed,
		ProxyType: "forward", Rule: "domain-allowed", Count: 8,
	}}}
	_, events = tracker.ApplyPolicy(sandbox, grown, now.Add(10*time.Second))
	if len(events) != 1 || events[0].Kind != KindHostAllowed {
		t.Fatalf("grown policy events = %+v, want one host.allowed", events)
	}
	if events[0].Host == nil || events[0].Host.Delta != 3 {
		t.Fatalf("delta = %+v, want 3", events[0].Host)
	}

	withBlocked := &PolicyLog{Entries: []HostEntry{
		{Host: "api.anthropic.com", Verdict: VerdictAllowed, ProxyType: "forward", Rule: "domain-allowed", Count: 8},
		{Host: "blocked.example.com", Verdict: VerdictBlocked, ProxyType: "transparent", Rule: "domain-blocked", Count: 2},
	}}
	entries, events = tracker.ApplyPolicy(sandbox, withBlocked, now.Add(20*time.Second))
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}
	if len(events) != 1 || events[0].Kind != KindHostBlocked {
		t.Fatalf("blocked policy events = %+v, want one host.blocked", events)
	}
	if events[0].Host == nil || events[0].Host.Delta != 2 {
		t.Fatalf("blocked delta = %+v, want 2", events[0].Host)
	}
}

func TestTrackerPolicyCounterReset(t *testing.T) {
	tracker := NewTracker()
	now := time.Unix(1700000000, 0)
	first := &PolicyLog{Entries: []HostEntry{{
		Host: "api.anthropic.com", Verdict: VerdictAllowed, Count: 5,
	}}}
	tracker.ApplyPolicy("cloma-demo", first, now)

	// The proxy restarted and its counters went backwards: treat the host as
	// newly seen again instead of emitting a negative delta.
	reset := &PolicyLog{Entries: []HostEntry{{
		Host: "api.anthropic.com", Verdict: VerdictAllowed, Count: 1,
	}}}
	_, events := tracker.ApplyPolicy("cloma-demo", reset, now.Add(10*time.Second))
	if len(events) != 1 || events[0].Kind != KindHostAllowed || events[0].Host.Delta != 1 {
		t.Fatalf("reset events = %+v, want one host.allowed delta=1", events)
	}
}
