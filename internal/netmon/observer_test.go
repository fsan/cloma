package netmon

import (
	"context"
	"errors"
	"testing"
)

type fakeSource struct {
	statuses    []SandboxStatus
	snapshots   map[string]Snapshot
	policies    map[string]*PolicyLog
	snapshotErr error
	policyErr   error
	listErr     error
}

func (f *fakeSource) Sandboxes(ctx context.Context) ([]SandboxStatus, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.statuses, nil
}

func (f *fakeSource) Snapshot(ctx context.Context, sandboxName string) (Snapshot, error) {
	if f.snapshotErr != nil {
		return Snapshot{}, f.snapshotErr
	}
	return f.snapshots[sandboxName], nil
}

func (f *fakeSource) Policy(ctx context.Context, sandboxName string) (*PolicyLog, error) {
	if f.policyErr != nil {
		return nil, f.policyErr
	}
	if log, ok := f.policies[sandboxName]; ok && log != nil {
		return log, nil
	}
	return &PolicyLog{}, nil
}

func TestObserverPollSocketsAndPolicy(t *testing.T) {
	source := &fakeSource{
		statuses: []SandboxStatus{
			{Name: "cloma-demo", Status: "running", Agent: "claude"},
			{Name: "cloma-other", Status: "running"},
		},
		snapshots: map[string]Snapshot{
			"cloma-demo": {
				Gateway: "192.168.0.1",
				Source:  "ss",
				Sockets: []Socket{{
					Protocol: "tcp", State: "ESTABLISHED", Inode: "1",
					Local:   Endpoint{Host: "192.168.0.10", Port: 52134},
					Remote:  Endpoint{Host: "192.168.0.1", Port: 11434},
					Process: "node", PID: 42,
				}},
			},
		},
		policies: map[string]*PolicyLog{
			"cloma-demo": {Entries: []HostEntry{{
				Host: "api.anthropic.com", Verdict: VerdictAllowed, ProxyType: "forward",
				Rule: "domain-allowed", Count: 5,
			}}},
		},
	}

	store := NewStore(100)
	observer := NewObserver(source, store)
	observer.Sandboxes = []string{"cloma-demo"}

	ctx := context.Background()
	observer.pollSockets(ctx)
	observer.pollPolicy(ctx)

	summaries := store.Sandboxes()
	if len(summaries) != 1 || summaries[0].Name != "cloma-demo" {
		t.Fatalf("summaries = %+v, want only cloma-demo", summaries)
	}
	if summaries[0].Outbound != 1 {
		t.Errorf("outbound = %d, want 1", summaries[0].Outbound)
	}
	if !summaries[0].PolicySupported {
		t.Errorf("policy supported = false, want true")
	}

	flows := store.Flows(Filter{})
	if len(flows) != 1 || flows[0].Host != "host.docker.internal" || flows[0].Service != "ollama" {
		t.Fatalf("flows = %+v", flows)
	}

	hosts := store.Hosts(Filter{})
	if len(hosts) != 1 || hosts[0].Host != "api.anthropic.com" {
		t.Fatalf("hosts = %+v", hosts)
	}

	// A changed policy count produces a live host event.
	source.policies["cloma-demo"].Entries[0].Count = 9
	observer.pollPolicy(ctx)
	var sawHost bool
	for _, event := range store.Events(Filter{}, 0, 0) {
		if event.Kind == KindHostAllowed && event.Host != nil && event.Host.Delta == 4 {
			sawHost = true
		}
	}
	if !sawHost {
		t.Fatalf("no host.allowed delta=4 event in %+v", store.Events(Filter{}, 0, 0))
	}

	// Stopping the sandbox closes its flows and keeps the summary.
	source.statuses[0].Status = "stopped"
	observer.pollSockets(ctx)
	if flows := store.Flows(Filter{}); len(flows) != 0 {
		t.Fatalf("flows after stop = %+v, want none", flows)
	}
	if summaries := store.Sandboxes(); len(summaries) != 1 || summaries[0].Status != "stopped" {
		t.Fatalf("summaries after stop = %+v", summaries)
	}
	var sawClose bool
	for _, event := range store.Events(Filter{}, 0, 0) {
		if event.Kind == KindClose {
			sawClose = true
		}
	}
	if !sawClose {
		t.Fatalf("no close event after stop")
	}
}

func TestObserverSnapshotErrorIsReportedOnce(t *testing.T) {
	source := &fakeSource{
		statuses:    []SandboxStatus{{Name: "cloma-demo", Status: "running"}},
		snapshotErr: errors.New("exec failed"),
	}
	store := NewStore(100)
	observer := NewObserver(source, store)

	ctx := context.Background()
	observer.pollSockets(ctx)
	observer.pollSockets(ctx)

	summaries := store.Sandboxes()
	if len(summaries) != 1 || summaries[0].Error == "" {
		t.Fatalf("summary error not recorded: %+v", summaries)
	}

	// Rate limiting keeps the second poll from adding a duplicate error.
	errorEvents := 0
	for _, event := range store.Events(Filter{}, 0, 0) {
		if event.Kind == KindError {
			errorEvents++
		}
	}
	if errorEvents != 1 {
		t.Fatalf("error events = %d, want 1 (rate-limited)", errorEvents)
	}
}

func TestObserverPolicyUnsupported(t *testing.T) {
	source := &fakeSource{
		statuses:  []SandboxStatus{{Name: "cloma-demo", Status: "running"}},
		policyErr: ErrPolicyUnsupported,
	}
	store := NewStore(100)
	observer := NewObserver(source, store)

	ctx := context.Background()
	observer.pollSockets(ctx)
	observer.pollPolicy(ctx)

	summaries := store.Sandboxes()
	if len(summaries) != 1 || summaries[0].PolicySupported {
		t.Fatalf("policy_supported = %+v, want false", summaries)
	}
	var sawWarning bool
	for _, event := range store.Events(Filter{}, 0, 0) {
		if event.Kind == KindWarning {
			sawWarning = true
		}
	}
	if !sawWarning {
		t.Fatalf("no warning event for unsupported policy log")
	}
}

func TestObserverForgetsRemovedSandbox(t *testing.T) {
	source := &fakeSource{
		statuses:  []SandboxStatus{{Name: "cloma-demo", Status: "running"}},
		snapshots: map[string]Snapshot{"cloma-demo": {Source: "ss"}},
	}
	store := NewStore(100)
	observer := NewObserver(source, store)
	ctx := context.Background()

	observer.pollSockets(ctx)
	if summaries := store.Sandboxes(); len(summaries) != 1 {
		t.Fatalf("summaries = %+v", summaries)
	}

	source.statuses = nil
	observer.pollSockets(ctx)
	if summaries := store.Sandboxes(); len(summaries) != 0 {
		t.Fatalf("removed sandbox still present: %+v", summaries)
	}
}
