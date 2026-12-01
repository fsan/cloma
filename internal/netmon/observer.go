package netmon

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Source supplies raw observations: sandbox discovery, socket snapshots and
// proxy policy logs.
type Source interface {
	Sandboxes(ctx context.Context) ([]SandboxStatus, error)
	Snapshot(ctx context.Context, sandboxName string) (Snapshot, error)
	Policy(ctx context.Context, sandboxName string) (*PolicyLog, error)
}

// Observer polls a Source and feeds the Store. Socket snapshots run on
// Interval; policy logs change more slowly and run on PolicyInterval.
type Observer struct {
	Source         Source
	Store          *Store
	Interval       time.Duration
	PolicyInterval time.Duration

	// Sandboxes restricts observation to these sandbox names. When empty,
	// every cloma-managed sandbox (name starting with "cloma-") is observed.
	Sandboxes []string

	// Policy enables the host policy-log source.
	Policy bool

	// Logger receives diagnostic lines (nil discards them).
	Logger func(format string, args ...any)

	tracker           *Tracker
	known             map[string]bool
	lastReport        map[string]time.Time
	policyUnsupported bool
}

// NewObserver returns an Observer for source and store.
func NewObserver(source Source, store *Store) *Observer {
	return &Observer{
		Source:         source,
		Store:          store,
		Interval:       2 * time.Second,
		PolicyInterval: 10 * time.Second,
		Policy:         true,
		tracker:        NewTracker(),
		known:          make(map[string]bool),
		lastReport:     make(map[string]time.Time),
	}
}

// Run observes until ctx is cancelled.
func (o *Observer) Run(ctx context.Context) error {
	if o.Source == nil {
		return errors.New("network observer: no source configured")
	}
	if o.Store == nil {
		return errors.New("network observer: no store configured")
	}
	if o.tracker == nil {
		o.tracker = NewTracker()
	}
	if o.known == nil {
		o.known = make(map[string]bool)
	}
	if o.lastReport == nil {
		o.lastReport = make(map[string]time.Time)
	}

	interval := o.Interval
	if interval < 250*time.Millisecond {
		interval = 250 * time.Millisecond
	}

	o.pollSockets(ctx)
	if o.Policy {
		o.pollPolicy(ctx)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var policyTicker *time.Ticker
	var policyC <-chan time.Time
	if o.Policy {
		policyInterval := o.PolicyInterval
		if policyInterval <= 0 {
			policyInterval = 10 * time.Second
		}
		policyTicker = time.NewTicker(policyInterval)
		defer policyTicker.Stop()
		policyC = policyTicker.C
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			o.pollSockets(ctx)
		case <-policyC:
			o.pollPolicy(ctx)
		}
	}
}

type snapshotResult struct {
	snapshot Snapshot
	err      error
}

// discoveryTimeout bounds one sandbox-CLI listing so a hung CLI cannot stall
// the observation loop.
const discoveryTimeout = 10 * time.Second

func (o *Observer) pollSockets(ctx context.Context) {
	listCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	statuses, err := o.Source.Sandboxes(listCtx)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		o.report("", KindError, fmt.Sprintf("sandbox discovery failed: %v", err))
		return
	}

	now := time.Now()
	seen := make(map[string]bool, len(statuses))
	var targets []SandboxStatus

	for _, status := range statuses {
		if !o.inScope(status.Name) {
			continue
		}
		seen[status.Name] = true
		o.known[status.Name] = true
		o.Store.SetSandbox(status)

		if !IsRunning(status.Status) {
			if events := o.tracker.StopSandbox(status.Name, now); len(events) > 0 {
				o.Store.AddEvents(events...)
			}
			o.Store.ClearFlows(status.Name)
			o.Store.SetError(status.Name, "")
			continue
		}
		targets = append(targets, status)
	}

	// Sandboxes that disappeared from the CLI entirely.
	for name := range o.known {
		if seen[name] {
			continue
		}
		if events := o.tracker.StopSandbox(name, now); len(events) > 0 {
			o.Store.AddEvents(events...)
		}
		o.tracker.Forget(name)
		o.Store.RemoveSandbox(name)
		delete(o.known, name)
	}

	if len(targets) == 0 {
		return
	}

	results := o.snapshotAll(ctx, targets)
	if ctx.Err() != nil {
		return
	}
	for _, status := range targets {
		result, ok := results[status.Name]
		if !ok {
			continue
		}
		if result.err != nil {
			o.Store.SetError(status.Name, result.err.Error())
			o.report(status.Name, KindError, fmt.Sprintf("failed to inspect %s: %v", status.Name, result.err))
			continue
		}
		flows, events := o.tracker.ApplySnapshot(status.Name, result.snapshot, now)
		o.Store.SetFlows(status.Name, flows)
		o.Store.AddEvents(events...)
	}
}

// snapshotAll snapshots the running targets with bounded concurrency so a
// large number of sandboxes do not spawn one CLI process each at once.
func (o *Observer) snapshotAll(ctx context.Context, targets []SandboxStatus) map[string]snapshotResult {
	const concurrency = 4

	results := make(map[string]snapshotResult, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)

	for _, target := range targets {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			snapshot, err := o.Source.Snapshot(ctx, name)
			mu.Lock()
			results[name] = snapshotResult{snapshot: snapshot, err: err}
			mu.Unlock()
		}(target.Name)
	}
	wg.Wait()
	return results
}

func (o *Observer) pollPolicy(ctx context.Context) {
	if !o.Policy || o.policyUnsupported {
		return
	}

	now := time.Now()
	for _, summary := range o.Store.Sandboxes() {
		if !o.inScope(summary.Name) || !IsRunning(summary.Status) {
			continue
		}

		log, err := o.Source.Policy(ctx, summary.Name)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, ErrPolicyUnsupported) {
				o.policyUnsupported = true
				for _, other := range o.Store.Sandboxes() {
					o.Store.SetPolicySupported(other.Name, false)
				}
				o.report("", KindWarning, "sandbox proxy policy log unavailable; host-level allow/block decisions will not be shown")
				return
			}
			o.report(summary.Name, KindError, fmt.Sprintf("failed to read policy log for %s: %v", summary.Name, err))
			continue
		}

		o.Store.SetPolicySupported(summary.Name, true)
		hosts, events := o.tracker.ApplyPolicy(summary.Name, log, now)
		o.Store.SetHosts(summary.Name, hosts)
		o.Store.AddEvents(events...)
	}
}

// report emits a diagnostic event, rate-limited per target/message so a
// persistent failure does not flood the stream or the UI.
func (o *Observer) report(target string, kind Kind, message string) {
	key := target + "|" + message
	if last, ok := o.lastReport[key]; ok && time.Since(last) < time.Minute {
		return
	}
	if len(o.lastReport) > 512 {
		o.lastReport = make(map[string]time.Time)
	}
	o.lastReport[key] = time.Now()

	if o.Logger != nil {
		o.Logger("%s", message)
	}
	if o.Store != nil {
		o.Store.AddEvents(Event{Time: time.Now(), Kind: kind, Sandbox: target, Message: message})
	}
}

func (o *Observer) inScope(name string) bool {
	if len(o.Sandboxes) == 0 {
		return DefaultScope(name)
	}
	for _, wanted := range o.Sandboxes {
		if wanted == name {
			return true
		}
	}
	return false
}

// DefaultScope reports whether a sandbox name belongs to cloma.
func DefaultScope(name string) bool {
	return strings.HasPrefix(name, "cloma-")
}

// IsRunning reports whether a sandbox status means it can be inspected.
func IsRunning(status string) bool {
	return strings.EqualFold(status, "running") || strings.EqualFold(status, "active")
}

// SnapshotFlows performs a one-shot socket snapshot for a sandbox and returns
// its flows, without keeping any state.
func SnapshotFlows(ctx context.Context, source Source, sandboxName string, now time.Time) ([]Flow, error) {
	snapshot, err := source.Snapshot(ctx, sandboxName)
	if err != nil {
		return nil, err
	}
	return flowsFromSnapshot(sandboxName, snapshot, now), nil
}
