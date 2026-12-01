package netmon

import (
	"strconv"
	"testing"
	"time"
)

func TestStoreAggregatesAndFilters(t *testing.T) {
	store := NewStore(100)
	store.SetSandbox(SandboxStatus{Name: "cloma-a", Status: "running", Agent: "claude"})
	store.SetSandbox(SandboxStatus{Name: "cloma-b", Status: "stopped"})

	now := time.Now()
	store.SetFlows("cloma-a", []Flow{
		{ID: "in", Sandbox: "cloma-a", Direction: DirectionInbound, Protocol: "tcp",
			Local: Endpoint{Host: "192.168.0.10", Port: 3080}, Remote: Endpoint{Host: "192.168.0.1", Port: 50000},
			BytesSent: 100, BytesRecv: 200, FirstSeen: now, LastSeen: now},
		{ID: "listen", Sandbox: "cloma-a", Direction: DirectionListen, Protocol: "tcp",
			Local: Endpoint{Host: "0.0.0.0", Port: 3080}, FirstSeen: now, LastSeen: now},
		{ID: "out", Sandbox: "cloma-a", Direction: DirectionOutbound, Protocol: "tcp",
			Local: Endpoint{Host: "192.168.0.10", Port: 52134}, Remote: Endpoint{Host: "1.2.3.4", Port: 443},
			BytesSent: 300, BytesRecv: 400, FirstSeen: now, LastSeen: now},
	})
	store.SetHosts("cloma-a", []HostEntry{
		{Sandbox: "cloma-a", Host: "api.anthropic.com", Verdict: VerdictAllowed, Count: 3},
		{Sandbox: "cloma-a", Host: "blocked.example.com", Verdict: VerdictBlocked, Count: 1},
	})

	summaries := store.Sandboxes()
	if len(summaries) != 2 {
		t.Fatalf("summaries = %d, want 2", len(summaries))
	}
	var a SandboxSummary
	for _, summary := range summaries {
		if summary.Name == "cloma-a" {
			a = summary
		}
	}
	if a.Connections != 2 || a.Listeners != 1 || a.Inbound != 1 || a.Outbound != 1 {
		t.Errorf("counts = %+v, want 2 conn / 1 listen / 1 in / 1 out", a)
	}
	if a.BytesSent != 400 || a.BytesReceived != 600 {
		t.Errorf("bytes = %d/%d, want 400/600", a.BytesSent, a.BytesReceived)
	}
	if a.AllowedHosts != 1 || a.BlockedHosts != 1 {
		t.Errorf("hosts = %d/%d, want 1 allowed / 1 blocked", a.AllowedHosts, a.BlockedHosts)
	}

	outbound := store.Flows(Filter{Directions: map[Direction]bool{DirectionOutbound: true}})
	if len(outbound) != 1 || outbound[0].ID != "out" {
		t.Fatalf("outbound flows = %+v", outbound)
	}

	blocked := store.Hosts(Filter{Verdicts: map[Verdict]bool{VerdictBlocked: true}})
	if len(blocked) != 1 || blocked[0].Host != "blocked.example.com" {
		t.Fatalf("blocked hosts = %+v", blocked)
	}

	searched := store.Flows(Filter{Query: "443"})
	if len(searched) != 1 || searched[0].ID != "out" {
		t.Fatalf("query flows = %+v", searched)
	}
}

func TestStoreEventRing(t *testing.T) {
	store := NewStore(3)
	for i := 1; i <= 5; i++ {
		store.AddEvents(Event{Kind: KindOpen, Sandbox: "cloma-a", Message: strconv.Itoa(i)})
	}

	events := store.Events(Filter{}, 0, 0)
	if len(events) != 3 {
		t.Fatalf("retained events = %d, want 3", len(events))
	}
	if events[0].Seq != 3 || events[2].Seq != 5 {
		t.Errorf("seqs = %d..%d, want 3..5", events[0].Seq, events[2].Seq)
	}

	events = store.Events(Filter{}, 4, 0)
	if len(events) != 1 || events[0].Seq != 5 {
		t.Fatalf("since=4 events = %+v", events)
	}

	events = store.Events(Filter{}, 0, 1)
	if len(events) != 1 || events[0].Message != "5" {
		t.Fatalf("limit=1 events = %+v", events)
	}

	if got := store.LastSeq(); got != 5 {
		t.Errorf("LastSeq = %d, want 5", got)
	}
}

func TestStoreSubscribeReplayAndLive(t *testing.T) {
	store := NewStore(100)
	store.AddEvents(
		Event{Kind: KindOpen, Sandbox: "cloma-a", Message: "one"},
		Event{Kind: KindOpen, Sandbox: "cloma-a", Message: "two"},
		Event{Kind: KindOpen, Sandbox: "cloma-b", Message: "other"},
	)

	events, cancel := store.Subscribe(Filter{Sandboxes: map[string]bool{"cloma-a": true}}, 1)
	defer cancel()

	first := <-events
	if first.Message != "two" || first.Seq != 2 {
		t.Errorf("first replayed event = %+v, want seq 2 two", first)
	}

	store.AddEvents(Event{Kind: KindClose, Sandbox: "cloma-a", Message: "live"})
	live := <-events
	if live.Message != "live" || live.Seq != 4 {
		t.Errorf("live event = %+v, want seq 4 live", live)
	}

	// Events for a filtered-out sandbox are not delivered.
	store.AddEvents(Event{Kind: KindOpen, Sandbox: "cloma-b", Message: "ignored"})
	select {
	case event := <-events:
		t.Fatalf("received filtered-out event: %+v", event)
	case <-time.After(50 * time.Millisecond):
	}
}
