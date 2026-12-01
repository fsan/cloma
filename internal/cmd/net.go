package cmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/fsan/cloma/internal/netmon"
	"github.com/spf13/cobra"
)

// Flags for `cloma net serve`.
var (
	netAddr           string
	netInterval       time.Duration
	netPolicyInterval time.Duration
	netSandboxFlags   []string
	netToken          string
	netOpenBrowser    bool
	netNoPolicy       bool
)

// Flags for `cloma net watch`.
var (
	netWatchInterval  time.Duration
	netWatchDirection string
	netWatchQuery     string
	netWatchAPI       string
	netWatchToken     string
	netWatchNoPolicy  bool
	netWatchNoColor   bool
)

// Flags for `cloma net flows`.
var (
	netFlowsDirection string
	netFlowsQuery     string
	netFlowsListeners bool
	netFlowsTimeout   time.Duration
)

// Flags for `cloma net hosts`.
var netHostsVerdict string

var netCmd = &cobra.Command{
	Use:   "net",
	Short: "Inspect inbound and outbound sandbox network traffic",
	Long: `Inspect network traffic from cloma sandboxes.

The inspection layer combines two sources:

  - live sockets read inside each running sandbox (with ss, or /proc/net as a
    fallback): direction, local and peer addresses, owning process, state and
    byte counters;
  - the sandbox proxy's policy log (sbx policy log --json): the external hosts
    each sandbox contacted, whether they were allowed or blocked, the matching
    rule and the request count.

Packet capture (cloma net capture) records full packets with tcpdump into
Wireshark-ready pcap files, one per sandbox.

Subcommands:
  serve    Start the HTTP API and web UI.
  watch    Stream flow and policy events to the console.
  flows    Print a one-shot table of active connections.
  hosts    Print a one-shot table of proxy policy decisions.
  capture  Start/stop packet captures, list them, decode packets, download pcaps.`,
}

var netServeCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "serve",
	Short:         "Serve the network inspection API and web UI",
	Long: `Start a long-running observer that polls cloma sandboxes and exposes:

  GET /api/health      service and store status
  GET /api/sandboxes   per-sandbox flow and policy summaries
  GET /api/flows       active connections
  GET /api/hosts       proxy policy decisions per host
  GET /api/events      recent events
  GET /api/stream      live Server-Sent Events stream
  GET/POST/DELETE /api/captures  packet captures (start, stop, pcap, packets)
  GET /                embedded web UI

The server binds to loopback by default. Binding to another interface
requires --token, which clients pass as an Authorization: Bearer header or a
?token= query parameter.`,
	Example: `  cloma net serve
  cloma net serve --addr 127.0.0.1:9090 --interval 1s
  cloma net serve --sandbox cloma-demo --open`,
	RunE: runNetServe,
}

var netWatchCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "watch [sandbox...]",
	Short:         "Stream sandbox network events to the console",
	Long: `Stream flow and policy events as they happen, one line per event.

With no sandbox names, every cloma-managed sandbox is watched. --api attaches
to a running ` + "`cloma net serve`" + ` instance instead of inspecting sandboxes
locally, which also works when cloma runs on another machine behind a tunnel.

Direction values: inbound, outbound, listen, loopback.`,
	Example: `  cloma net watch
  cloma net watch cloma-demo --direction outbound
  cloma net watch --api http://127.0.0.1:8787 --json`,
	RunE: runNetWatch,
}

var netFlowsCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "flows [sandbox...]",
	Short:         "Print active sandbox connections",
	Long: `Print a one-shot snapshot of the active connections in running cloma
sandboxes. Use --json for machine-readable output and --listeners to include
listening sockets.`,
	Example: `  cloma net flows
  cloma net flows cloma-demo --direction outbound
  cloma net flows --json --listeners`,
	RunE: runNetFlows,
}

var netHostsCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "hosts [sandbox...]",
	Short:         "Print sandbox proxy policy decisions per host",
	Long: `Print the hosts contacted by cloma sandboxes according to the sandbox
proxy's policy log, including whether each request was allowed or blocked,
the matching rule, and the request count.

This requires the standalone sbx CLI; the legacy docker sandbox plugin has no
policy log.`,
	Example: `  cloma net hosts
  cloma net hosts cloma-demo --verdict blocked
  cloma net hosts --json`,
	RunE: runNetHosts,
}

func init() {
	rootCmd.AddCommand(netCmd)
	netCmd.AddCommand(netServeCmd, netWatchCmd, netFlowsCmd, netHostsCmd)

	netServeCmd.Flags().StringVar(&netAddr, "addr", "127.0.0.1:8787", "Address for the HTTP API and web UI")
	netServeCmd.Flags().DurationVar(&netInterval, "interval", 2*time.Second, "How often to sample sockets in each running sandbox")
	netServeCmd.Flags().DurationVar(&netPolicyInterval, "policy-interval", 10*time.Second, "How often to refresh the proxy policy log")
	netServeCmd.Flags().StringArrayVar(&netSandboxFlags, "sandbox", nil, "Observe only this sandbox (repeatable; default: all cloma-* sandboxes)")
	netServeCmd.Flags().StringVar(&netToken, "token", "", "Require this bearer token on API requests (required when not binding to loopback)")
	netServeCmd.Flags().BoolVar(&netOpenBrowser, "open", false, "Open the web UI in the default browser")
	netServeCmd.Flags().BoolVar(&netNoPolicy, "no-policy", false, "Do not read the sandbox proxy policy log")

	netWatchCmd.Flags().DurationVar(&netWatchInterval, "interval", 2*time.Second, "How often to sample sockets in each running sandbox")
	netWatchCmd.Flags().StringVar(&netWatchDirection, "direction", "", "Only show flows in this direction: inbound, outbound, listen or loopback")
	netWatchCmd.Flags().StringVar(&netWatchQuery, "q", "", "Only show events whose sandbox, address, host, process or rule contains this text")
	netWatchCmd.Flags().StringVar(&netWatchAPI, "api", "", "Attach to a running cloma net serve instance instead of inspecting sandboxes locally")
	netWatchCmd.Flags().StringVar(&netWatchToken, "token", "", "Bearer token for --api")
	netWatchCmd.Flags().BoolVar(&netWatchNoPolicy, "no-policy", false, "Do not read the sandbox proxy policy log")
	netWatchCmd.Flags().BoolVar(&netWatchNoColor, "no-color", false, "Disable ANSI colors")

	netFlowsCmd.Flags().StringVar(&netFlowsDirection, "direction", "", "Only show flows in this direction: inbound, outbound, listen or loopback")
	netFlowsCmd.Flags().StringVar(&netFlowsQuery, "q", "", "Only show flows matching this text")
	netFlowsCmd.Flags().BoolVar(&netFlowsListeners, "listeners", false, "Include listening sockets (the sandbox's inbound surface)")
	netFlowsCmd.Flags().DurationVar(&netFlowsTimeout, "timeout", 30*time.Second, "Overall timeout for the snapshot")

	netHostsCmd.Flags().StringVar(&netHostsVerdict, "verdict", "", "Only show hosts with this verdict: allowed or blocked")
}

// ---- serve -------------------------------------------------------------

func runNetServe(cmd *cobra.Command, args []string) error {
	if err := validateListenAddress(netAddr, netToken); err != nil {
		return err
	}

	scope, err := normalizeScope(netSandboxFlags)
	if err != nil {
		return err
	}

	store := netmon.NewStore(netmon.DefaultMaxEvents)
	source := netmon.NewSandboxSource()
	source.PolicyEnabled = !netNoPolicy
	observer := netmon.NewObserver(source, store)
	observer.Interval = netInterval
	observer.PolicyInterval = netPolicyInterval
	observer.Policy = !netNoPolicy
	observer.Sandboxes = scope
	observer.Logger = func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "cloma net: "+format+"\n", args...)
	}

	api := netmon.NewAPI(store, Version)
	api.Token = netToken
	api.PolicyEnabled = !netNoPolicy

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	observerDone := make(chan error, 1)
	go func() { observerDone <- observer.Run(ctx) }()

	handler := api.Handler()
	listener, err := net.Listen("tcp", netAddr)
	if err != nil {
		return fmt.Errorf("failed to listen on %s: %w", netAddr, err)
	}

	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	baseURL := "http://" + displayAddress(listener.Addr().String())
	uiURL := baseURL + "/"
	if netToken != "" {
		uiURL += "?token=" + url.QueryEscape(netToken)
	}
	watchCommand := "cloma net watch --api " + baseURL
	if netToken != "" {
		watchCommand += " --token " + netToken
	}
	fmt.Printf("Network inspector API: %s\n", baseURL)
	fmt.Printf("Web UI:                %s\n", uiURL)
	fmt.Printf("Stream from the CLI:   %s\n", watchCommand)
	if netNoPolicy {
		fmt.Println("Policy log:            disabled (--no-policy)")
	}
	fmt.Println()

	if netOpenBrowser {
		openBrowser(uiURL)
	}

	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	// Stop the observer before waiting for it, including when Serve failed
	// before a signal ever arrived.
	cancel()
	if observeErr := <-observerDone; observeErr != nil && err == nil {
		err = observeErr
	}
	return err
}

// validateListenAddress refuses to expose process and network metadata on a
// non-loopback interface without a token.
func validateListenAddress(addr, token string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --addr %q: %w", addr, err)
	}
	if token != "" {
		return nil
	}
	if host == "" {
		return fmt.Errorf("refusing to bind %s without authentication: use a loopback address (for example 127.0.0.1:8787) or pass --token", addr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("refusing to bind non-loopback address %q without authentication: pass --token or bind loopback", addr)
}

func displayAddress(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host + ":" + port
}

// normalizeScope validates the --sandbox filter and returns it, or nil for the
// default (all cloma-managed sandboxes).
func normalizeScope(names []string) ([]string, error) {
	var scope []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		scope = append(scope, name)
	}
	return scope, nil
}

func openBrowser(target string) {
	var cmd *exec.Cmd
	switch {
	case fileExists("/usr/bin/open"):
		cmd = exec.Command("open", target)
	case fileExists("/usr/bin/xdg-open"):
		cmd = exec.Command("xdg-open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	if err := cmd.Start(); err == nil {
		go cmd.Wait()
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ---- watch -------------------------------------------------------------

func runNetWatch(cmd *cobra.Command, args []string) error {
	direction, err := parseDirectionFlag(netWatchDirection)
	if err != nil {
		return err
	}
	scope, err := normalizeScope(args)
	if err != nil {
		return err
	}

	printer := &eventPrinter{
		out:   os.Stdout,
		json:  jsonOutput,
		color: !netWatchNoColor && os.Getenv("NO_COLOR") == "" && stdoutIsTerminal(),
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	if netWatchAPI != "" {
		return watchRemote(ctx, printer, direction, scope)
	}

	source := netmon.NewSandboxSource()
	source.PolicyEnabled = !netWatchNoPolicy

	statuses, err := source.Sandboxes(ctx)
	if err != nil {
		return fmt.Errorf("failed to list sandboxes: %w", err)
	}
	for _, name := range scope {
		status := statusBySandbox(statuses, name)
		if status == nil {
			return fmt.Errorf("sandbox %q not found (see `cloma list`)", name)
		}
		if !netmon.IsRunning(status.Status) {
			fmt.Fprintf(os.Stderr, "cloma net: %s is %s; waiting for it to run\n", name, status.Status)
		}
	}

	store := netmon.NewStore(netmon.DefaultMaxEvents)
	observer := netmon.NewObserver(source, store)
	observer.Interval = netWatchInterval
	observer.Policy = !netWatchNoPolicy
	observer.Sandboxes = scope
	observer.Logger = func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "cloma net: "+format+"\n", args...)
	}

	filter := netmon.Filter{
		Sandboxes:  scopeSet(scope),
		Directions: directionSet(direction),
		Query:      netWatchQuery,
	}
	events, unsubscribe := store.Subscribe(filter, 0)
	defer unsubscribe()

	observerDone := make(chan error, 1)
	go func() { observerDone <- observer.Run(ctx) }()

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-observerDone:
			return err
		case event := <-events:
			printer.Print(event)
		}
	}
}

// watchRemote streams events from a running `cloma net serve` over SSE.
func watchRemote(ctx context.Context, printer *eventPrinter, direction string, scope []string) error {
	baseURL := strings.TrimRight(netWatchAPI, "/")
	if !strings.Contains(baseURL, "://") {
		baseURL = "http://" + baseURL
	}

	for {
		err := streamOnce(ctx, baseURL, printer, direction, scope)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errUnauthorized) {
			return err
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "cloma net: stream error: %v (reconnecting)\n", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}

var errUnauthorized = errors.New("unauthorized: pass --token or the server's --token value")

func streamOnce(ctx context.Context, baseURL string, printer *eventPrinter, direction string, scope []string) error {
	params := url.Values{}
	for _, name := range scope {
		params.Add("sandbox", name)
	}
	if direction != "" {
		params.Set("direction", direction)
	}
	if netWatchQuery != "" {
		params.Set("q", netWatchQuery)
	}
	if netWatchToken != "" {
		params.Set("token", netWatchToken)
	}
	// On the first connection, replay recent events so the console starts with
	// the current state instead of waiting for the next change.
	params.Set("since", fmt.Sprintf("%d", printer.lastSeq))

	target := baseURL + "/api/stream"
	if encoded := params.Encode(); encoded != "" {
		target += "?" + encoded
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if netWatchToken != "" {
		req.Header.Set("Authorization", "Bearer "+netWatchToken)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return errUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}

	return consumeSSE(resp.Body, printer)
}

// consumeSSE reads a text/event-stream and prints each event.
func consumeSSE(body io.Reader, printer *eventPrinter) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var (
		eventName string
		data      []string
		lastID    uint64
	)

	dispatch := func() {
		if len(data) == 0 {
			eventName, data = "", nil
			return
		}
		var event netmon.Event
		if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &event); err != nil {
			eventName, data = "", nil
			return
		}
		if event.Kind == "" && eventName != "" {
			event.Kind = netmon.Kind(eventName)
		}
		if event.Seq == 0 && lastID > 0 {
			event.Seq = lastID
		}
		if event.Kind != "" && event.Kind != "hello" {
			printer.Print(event)
		}
		eventName, data = "", nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			dispatch()
		case strings.HasPrefix(line, ":"):
			// Comment / heartbeat.
		case strings.HasPrefix(line, "event:"):
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "id:"):
			if n, err := parseUint(strings.TrimSpace(strings.TrimPrefix(line, "id:"))); err == nil {
				lastID = n
			}
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	dispatch()
	return scanner.Err()
}

func parseUint(s string) (uint64, error) {
	return strconv.ParseUint(s, 10, 64)
}

func scopeSet(scope []string) map[string]bool {
	if len(scope) == 0 {
		return nil
	}
	set := make(map[string]bool, len(scope))
	for _, name := range scope {
		set[name] = true
	}
	return set
}

func directionSet(direction string) map[netmon.Direction]bool {
	if direction == "" {
		return nil
	}
	return map[netmon.Direction]bool{netmon.Direction(direction): true}
}

func parseDirectionFlag(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	switch value {
	case "", string(netmon.DirectionInbound), string(netmon.DirectionOutbound),
		string(netmon.DirectionListen), string(netmon.DirectionLoopback):
		return value, nil
	default:
		return "", fmt.Errorf("invalid --direction %q: use inbound, outbound, listen or loopback", value)
	}
}

func stdoutIsTerminal() bool {
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// ---- event printer -----------------------------------------------------

type eventPrinter struct {
	out     io.Writer
	json    bool
	color   bool
	lastSeq uint64
}

func (p *eventPrinter) Print(event netmon.Event) {
	if event.Seq > p.lastSeq {
		p.lastSeq = event.Seq
	}
	if p.json {
		_ = json.NewEncoder(p.out).Encode(event)
		return
	}
	fmt.Fprintln(p.out, formatNetEvent(event, p.color))
}

// ANSI colors matching the web UI's validated palette.
const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[38;2;156;156;156m"
	ansiOut    = "\x1b[38;2;51;140;237m"
	ansiIn     = "\x1b[38;2;0;168;136m"
	ansiListen = "\x1b[38;2;152;135;239m"
	ansiGood   = "\x1b[38;2;10;172;35m"
	ansiBad    = "\x1b[38;2;220;60;61m"
	ansiWarn   = "\x1b[38;2;251;179;21m"
)

func colorize(text, color string, enabled bool) string {
	if !enabled {
		return text
	}
	return color + text + ansiReset
}

// formatNetEvent renders one inspection event as a console line.
func formatNetEvent(event netmon.Event, color bool) string {
	clock := "--:--:--"
	if !event.Time.IsZero() {
		clock = event.Time.Local().Format("15:04:05")
	}
	sandbox := event.Sandbox
	if sandbox == "" {
		sandbox = "-"
	}

	switch event.Kind {
	case netmon.KindSnapshot:
		return fmt.Sprintf("%s %s %s %s",
			colorize(clock, ansiDim, color), sandbox,
			colorize("SNAP ", ansiDim, color), event.Message)

	case netmon.KindWarning:
		return fmt.Sprintf("%s %s %s %s",
			colorize(clock, ansiDim, color), sandbox,
			colorize("WARN ", ansiWarn, color), event.Message)

	case netmon.KindError:
		return fmt.Sprintf("%s %s %s %s",
			colorize(clock, ansiDim, color), sandbox,
			colorize("ERROR", ansiBad, color), event.Message)

	case netmon.KindHostAllowed, netmon.KindHostBlocked:
		host := event.Host
		if host == nil {
			return fmt.Sprintf("%s %s %s %s",
				colorize(clock, ansiDim, color), sandbox, "HOST ", event.Message)
		}
		verdictColor := ansiGood
		tag := "ALLOW "
		if host.Verdict == netmon.VerdictBlocked {
			verdictColor = ansiBad
			tag = "BLOCK "
		}
		parts := []string{
			colorize(clock, ansiDim, color),
			sandbox,
			colorize(tag, verdictColor, color),
			host.Host,
		}
		if host.ProxyType != "" {
			parts = append(parts, colorize(host.ProxyType, ansiDim, color))
		}
		if host.Delta > 0 || host.Count > 0 {
			delta := host.Delta
			if delta == 0 {
				delta = host.Count
			}
			parts = append(parts, fmt.Sprintf("×%d", delta))
			if host.Count > delta {
				parts = append(parts, fmt.Sprintf("(%d total)", host.Count))
			}
		}
		if host.Rule != "" {
			parts = append(parts, "rule="+host.Rule)
		}
		if host.Reason != "" {
			parts = append(parts, colorize(host.Reason, ansiDim, color))
		}
		return strings.Join(parts, " ")
	}

	// Flow events.
	if event.Flow == nil {
		return fmt.Sprintf("%s %s %s", colorize(clock, ansiDim, color), sandbox, event.Message)
	}
	flow := event.Flow
	dirColor := ansiOut
	switch flow.Direction {
	case netmon.DirectionInbound:
		dirColor = ansiIn
	case netmon.DirectionListen:
		dirColor = ansiListen
	case netmon.DirectionLoopback:
		dirColor = ansiDim
	}

	arrow := "->"
	from, to := flow.Local.String(), remoteEndpointString(flow)
	if flow.Direction == netmon.DirectionInbound {
		from, to = remoteEndpointString(flow), flow.Local.String()
	} else if flow.Direction == netmon.DirectionListen {
		to = ""
	}

	tag := fmt.Sprintf("%-6s", netmon.DirectionLabel(flow.Direction))
	switch event.Kind {
	case netmon.KindClose:
		tag, dirColor = "CLOSE ", ansiDim
	case netmon.KindState:
		tag, dirColor = "STATE ", ansiDim
	}

	parts := []string{
		colorize(clock, ansiDim, color),
		sandbox,
		colorize(tag, dirColor, color),
		flow.Protocol,
		from,
	}
	if to != "" {
		parts = append(parts, arrow, to)
	}
	if flow.Process != "" {
		process := flow.Process
		if flow.PID > 0 {
			process = fmt.Sprintf("%s(%d)", process, flow.PID)
		}
		parts = append(parts, process)
	}
	if flow.Service != "" {
		parts = append(parts, colorize(flow.Service, ansiDim, color))
	}
	if event.Kind == netmon.KindClose || flow.BytesSent > 0 || flow.BytesRecv > 0 {
		parts = append(parts, colorize(
			fmt.Sprintf("↑%s ↓%s", netmon.FormatBytes(flow.BytesSent), netmon.FormatBytes(flow.BytesRecv)),
			ansiDim, color))
	}
	if event.Message != "" {
		parts = append(parts, colorize(event.Message, ansiDim, color))
	}
	if event.Kind == netmon.KindClose && event.Message == "" {
		parts = append(parts, colorize("closed", ansiDim, color))
	}
	return strings.Join(parts, " ")
}

// remoteEndpointString prefers the annotated peer name (host.docker.internal,
// localhost) over the raw IP.
func remoteEndpointString(flow *netmon.Flow) string {
	if flow.Host != "" && flow.Host != flow.Remote.Host {
		return netmon.Endpoint{Host: flow.Host, Port: flow.Remote.Port}.String()
	}
	return flow.Remote.String()
}

// ---- flows -------------------------------------------------------------

func runNetFlows(cmd *cobra.Command, args []string) error {
	direction, err := parseDirectionFlag(netFlowsDirection)
	if err != nil {
		return err
	}
	scope, err := normalizeScope(args)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), netFlowsTimeout)
	defer cancel()

	source := netmon.NewSandboxSource()
	source.PolicyEnabled = false

	statuses, err := source.Sandboxes(ctx)
	if err != nil {
		return fmt.Errorf("failed to list sandboxes: %w", err)
	}

	names := selectSandboxes(statuses, scope)
	if len(names) == 0 {
		if len(scope) > 0 {
			return fmt.Errorf("no sandbox matched %s", strings.Join(scope, ", "))
		}
		fmt.Println("No cloma-managed sandboxes found.")
		return nil
	}

	filter := netmon.Filter{
		Sandboxes:  scopeSet(scope),
		Directions: directionSet(direction),
		Query:      netFlowsQuery,
	}

	now := time.Now()
	flows := make([]netmon.Flow, 0)
	for _, name := range names {
		status := statusBySandbox(statuses, name)
		if status == nil || !netmon.IsRunning(status.Status) {
			// Only warn when the user explicitly asked for this sandbox;
			// stopped sandboxes in the default scope are simply skipped.
			if status != nil && len(scope) > 0 {
				fmt.Fprintf(os.Stderr, "Warning: %s is %s; no live sockets to show\n", name, status.Status)
			}
			continue
		}
		snapshotFlows, err := netmon.SnapshotFlows(ctx, source, name, now)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not inspect %s: %v\n", name, err)
			continue
		}
		for _, flow := range snapshotFlows {
			// Asking for the listen direction implies listeners; otherwise
			// they are hidden unless --listeners is given.
			if !netFlowsListeners && direction != string(netmon.DirectionListen) && flow.Direction == netmon.DirectionListen {
				continue
			}
			if filter.MatchesFlow(flow) {
				flows = append(flows, flow)
			}
		}
	}

	sort.SliceStable(flows, func(i, j int) bool {
		if flows[i].Sandbox != flows[j].Sandbox {
			return flows[i].Sandbox < flows[j].Sandbox
		}
		if flows[i].Direction != flows[j].Direction {
			return flows[i].Direction < flows[j].Direction
		}
		return flows[i].Local.String() < flows[j].Local.String()
	})

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(flows)
	}

	if len(flows) == 0 {
		fmt.Println("No active connections.")
		return nil
	}

	writer := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "SANDBOX\tDIR\tPROTO\tSTATE\tLOCAL\tPEER\tPROCESS\tSERVICE\tSENT\tRECEIVED")
	for _, flow := range flows {
		process := flow.Process
		if process == "" {
			process = "-"
		} else if flow.PID > 0 {
			process = fmt.Sprintf("%s(%d)", process, flow.PID)
		}
		peer := remoteEndpointString(&flow)
		if flow.Direction == netmon.DirectionListen {
			peer = "-"
		}
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			flow.Sandbox,
			netmon.DirectionLabel(flow.Direction),
			flow.Protocol,
			orDash(flow.State),
			flow.Local.String(),
			peer,
			process,
			orDash(flow.Service),
			netmon.FormatBytes(flow.BytesSent),
			netmon.FormatBytes(flow.BytesRecv),
		)
	}
	return writer.Flush()
}

// ---- hosts -------------------------------------------------------------

func runNetHosts(cmd *cobra.Command, args []string) error {
	verdict := strings.ToLower(strings.TrimSpace(netHostsVerdict))
	if verdict != "" && verdict != string(netmon.VerdictAllowed) && verdict != string(netmon.VerdictBlocked) {
		return fmt.Errorf("invalid --verdict %q: use allowed or blocked", netHostsVerdict)
	}
	scope, err := normalizeScope(args)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	source := netmon.NewSandboxSource()
	statuses, err := source.Sandboxes(ctx)
	if err != nil {
		return fmt.Errorf("failed to list sandboxes: %w", err)
	}

	names := selectSandboxes(statuses, scope)
	if len(names) == 0 {
		if len(scope) > 0 {
			return fmt.Errorf("no sandbox matched %s", strings.Join(scope, ", "))
		}
		fmt.Println("No cloma-managed sandboxes found.")
		return nil
	}

	hosts := make([]netmon.HostEntry, 0)
	for _, name := range names {
		log, err := source.Policy(ctx, name)
		if err != nil {
			if errors.Is(err, netmon.ErrPolicyUnsupported) {
				return fmt.Errorf("the installed sandbox CLI has no network policy log (requires the standalone sbx CLI)")
			}
			fmt.Fprintf(os.Stderr, "Warning: could not read the policy log for %s: %v\n", name, err)
			continue
		}
		for _, entry := range log.Entries {
			if verdict != "" && string(entry.Verdict) != verdict {
				continue
			}
			hosts = append(hosts, entry)
		}
	}

	sort.SliceStable(hosts, func(i, j int) bool {
		if hosts[i].Sandbox != hosts[j].Sandbox {
			return hosts[i].Sandbox < hosts[j].Sandbox
		}
		if hosts[i].Verdict != hosts[j].Verdict {
			return hosts[i].Verdict == netmon.VerdictBlocked
		}
		return hosts[i].Host < hosts[j].Host
	})

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(hosts)
	}

	if len(hosts) == 0 {
		fmt.Println("No host decisions recorded.")
		return nil
	}

	writer := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "SANDBOX\tVERDICT\tHOST\tPROXY\tRULE\tREASON\tCOUNT\tLAST SEEN")
	for _, host := range hosts {
		lastSeen := "-"
		if host.LastSeen != nil {
			lastSeen = host.LastSeen.Local().Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
			host.Sandbox,
			strings.ToUpper(string(host.Verdict)),
			host.Host,
			orDash(host.ProxyType),
			orDash(host.Rule),
			orDash(host.Reason),
			host.Count,
			lastSeen,
		)
	}
	return writer.Flush()
}

// ---- helpers -----------------------------------------------------------

// selectSandboxes returns the names to inspect: the explicit scope when given,
// otherwise every cloma-managed sandbox.
func selectSandboxes(statuses []netmon.SandboxStatus, scope []string) []string {
	if len(scope) > 0 {
		wanted := make(map[string]bool, len(scope))
		for _, name := range scope {
			wanted[name] = true
		}
		var found []string
		for _, status := range statuses {
			if wanted[status.Name] {
				found = append(found, status.Name)
			}
		}
		sort.Strings(found)
		return found
	}

	var names []string
	for _, status := range statuses {
		if netmon.DefaultScope(status.Name) {
			names = append(names, status.Name)
		}
	}
	sort.Strings(names)
	return names
}

func statusBySandbox(statuses []netmon.SandboxStatus, name string) *netmon.SandboxStatus {
	for i := range statuses {
		if statuses[i].Name == name {
			return &statuses[i]
		}
	}
	return nil
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
