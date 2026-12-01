package netmon

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var webAssets embed.FS

// API serves the network inspection HTTP interface: JSON endpoints, a
// Server-Sent Events stream and the embedded web UI.
type API struct {
	Store *Store
	// Captures records tcpdump sessions on the host and in sandboxes.
	Captures *CaptureManager
	Version  string
	// Token, when set, requires an Authorization: Bearer header or a token
	// query parameter on every request.
	Token string
	// PolicyEnabled reports whether host-level policy decisions are available.
	PolicyEnabled bool

	started time.Time
	now     func() time.Time
}

// NewAPI returns an API for store.
func NewAPI(store *Store, version string) *API {
	return &API{
		Store:    store,
		Captures: NewCaptureManager(),
		Version:  version,
		started:  time.Now(),
		now:      time.Now,
	}
}

// Handler returns the HTTP handler for the API and embedded UI.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", a.handleHealth)
	mux.HandleFunc("GET /api/sandboxes", a.handleSandboxes)
	mux.HandleFunc("GET /api/flows", a.handleFlows)
	mux.HandleFunc("GET /api/hosts", a.handleHosts)
	mux.HandleFunc("GET /api/events", a.handleEvents)
	mux.HandleFunc("GET /api/stream", a.handleStream)
	mux.HandleFunc("GET /api/captures", a.handleCaptures)
	mux.HandleFunc("POST /api/captures/start", a.handleCaptureStart)
	mux.HandleFunc("POST /api/captures/stop", a.handleCaptureStop)
	mux.HandleFunc("GET /api/captures/{id}", a.handleCaptureGet)
	mux.HandleFunc("GET /api/captures/{id}/pcap", a.handleCapturePcap)
	mux.HandleFunc("GET /api/captures/{id}/packets", a.handleCapturePackets)
	mux.HandleFunc("GET /api/captures/{id}/packets/{number}", a.handleCapturePacketDetail)
	mux.HandleFunc("DELETE /api/captures/{id}", a.handleCaptureDelete)
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSONError(w, http.StatusNotFound, "unknown API endpoint")
	})

	sub, err := fs.Sub(webAssets, "web")
	if err != nil {
		// The embed directive guarantees this directory exists; keep the
		// server useful (API only) if it ever does not.
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			writeJSONError(w, http.StatusNotFound, "web UI not embedded")
		})
	} else {
		files := http.FileServer(http.FS(sub))
		mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			files.ServeHTTP(w, r)
		})
	}

	return a.withSecurity(a.withAuth(mux))
}

func (a *API) withSecurity(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'")
		next.ServeHTTP(w, r)
	})
}

func (a *API) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a.Token == "" {
			next.ServeHTTP(w, r)
			return
		}
		// The embedded UI assets carry no data and are needed before the page
		// can send the token; protect the API only.
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		token := r.Header.Get("Authorization")
		if strings.HasPrefix(token, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(token, "Bearer "))
		} else {
			token = ""
		}
		if token == "" {
			token = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(a.Token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="cloma net"`)
			writeJSONError(w, http.StatusUnauthorized, "missing or invalid token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type healthResponse struct {
	OK            bool    `json:"ok"`
	Version       string  `json:"version,omitempty"`
	UptimeSeconds float64 `json:"uptime_seconds"`
	Sandboxes     int     `json:"sandboxes"`
	Events        int     `json:"events"`
	Subscribers   int     `json:"subscribers"`
	PolicyEnabled bool    `json:"policy_enabled"`
}

func (a *API) handleHealth(w http.ResponseWriter, r *http.Request) {
	events, sandboxes, subscribers := a.Store.Stats()
	writeJSON(w, http.StatusOK, healthResponse{
		OK:            true,
		Version:       a.Version,
		UptimeSeconds: a.now().Sub(a.started).Seconds(),
		Sandboxes:     sandboxes,
		Events:        events,
		Subscribers:   subscribers,
		PolicyEnabled: a.PolicyEnabled,
	})
}

type sandboxesResponse struct {
	GeneratedAt time.Time        `json:"generated_at"`
	Sandboxes   []SandboxSummary `json:"sandboxes"`
}

func (a *API) handleSandboxes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, sandboxesResponse{
		GeneratedAt: a.now(),
		Sandboxes:   a.Store.Sandboxes(),
	})
}

type flowsResponse struct {
	GeneratedAt time.Time `json:"generated_at"`
	Flows       []Flow    `json:"flows"`
	Count       int       `json:"count"`
}

func (a *API) handleFlows(w http.ResponseWriter, r *http.Request) {
	filter := filterFromRequest(r, false)
	flows := a.Store.Flows(filter)
	if limit := queryInt(r, "limit", 0); limit > 0 && len(flows) > limit {
		flows = flows[:limit]
	}
	writeJSON(w, http.StatusOK, flowsResponse{GeneratedAt: a.now(), Flows: flows, Count: len(flows)})
}

type hostsResponse struct {
	GeneratedAt time.Time   `json:"generated_at"`
	Hosts       []HostEntry `json:"hosts"`
	Count       int         `json:"count"`
}

func (a *API) handleHosts(w http.ResponseWriter, r *http.Request) {
	filter := filterFromRequest(r, true)
	hosts := a.Store.Hosts(filter)
	if limit := queryInt(r, "limit", 0); limit > 0 && len(hosts) > limit {
		hosts = hosts[:limit]
	}
	writeJSON(w, http.StatusOK, hostsResponse{GeneratedAt: a.now(), Hosts: hosts, Count: len(hosts)})
}

type eventsResponse struct {
	Events  []Event `json:"events"`
	LastSeq uint64  `json:"last_seq"`
}

func (a *API) handleEvents(w http.ResponseWriter, r *http.Request) {
	filter := filterFromRequest(r, true)
	since := queryUint(r, "since", 0)
	limit := queryInt(r, "limit", 200)
	if limit <= 0 || limit > 5000 {
		limit = 200
	}
	writeJSON(w, http.StatusOK, eventsResponse{
		Events:  a.Store.Events(filter, since, limit),
		LastSeq: a.Store.LastSeq(),
	})
}

// handleStream streams events as Server-Sent Events. Filters use the same
// query parameters as /api/events. Without an explicit `since`, streaming
// starts at the current end of the log; EventSource reconnects send
// Last-Event-ID and resume exactly where they stopped.
func (a *API) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	filter := filterFromRequest(r, true)
	since := queryUint(r, "since", 0)
	switch {
	case r.Header.Get("Last-Event-ID") != "":
		// EventSource reconnects carry the newest delivered id; it is more
		// current than a since parameter captured when the URL was built.
		since = queryUintHeader(r, "Last-Event-ID")
	case r.URL.Query().Has("since"):
		// Explicit resume point; since=0 replays retained events.
	default:
		since = a.Store.LastSeq()
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	events, cancel := a.Store.Subscribe(filter, since)
	defer cancel()

	hello, _ := json.Marshal(map[string]any{
		"generated_at": a.now(),
		"sandboxes":    a.Store.Sandboxes(),
		"policy":       a.PolicyEnabled,
	})
	fmt.Fprintf(w, "event: hello\ndata: %s\n\n", hello)
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-events:
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Kind, data)
			flusher.Flush()
		case <-heartbeat.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		}
	}
}

// ---- packet captures --------------------------------------------------

type capturesResponse struct {
	GeneratedAt time.Time `json:"generated_at"`
	Captures    []Capture `json:"captures"`
	Errors      []string  `json:"errors,omitempty"`
}

type captureStartRequest struct {
	Sandboxes []string `json:"sandboxes"`
	Filter    string   `json:"filter"`
	Interface string   `json:"interface"`
	Snaplen   int      `json:"snaplen"`
}

type captureStopRequest struct {
	IDs       []string `json:"ids"`
	Sandboxes []string `json:"sandboxes"`
	All       bool     `json:"all"`
}

func (a *API) captureManager() *CaptureManager {
	if a.Captures == nil {
		a.Captures = NewCaptureManager()
	}
	return a.Captures
}

func (a *API) handleCaptures(w http.ResponseWriter, r *http.Request) {
	captures, err := a.captureManager().List()
	if err != nil {
		writeCaptureError(w, err)
		return
	}
	q := r.URL.Query()
	sandboxes := valueSet(queryValues(q, "sandbox"))
	statuses := valueSet(queryValues(q, "status"))
	out := make([]Capture, 0, len(captures))
	for _, capture := range captures {
		if len(sandboxes) > 0 && !sandboxes[capture.Sandbox] {
			continue
		}
		if len(statuses) > 0 && !statuses[string(capture.Status)] {
			continue
		}
		out = append(out, capture)
	}
	if limit := queryInt(r, "limit", 0); limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	writeJSON(w, http.StatusOK, capturesResponse{GeneratedAt: a.now(), Captures: out})
}

func (a *API) handleCaptureGet(w http.ResponseWriter, r *http.Request) {
	capture, err := a.captureManager().Get(r.PathValue("id"))
	if err != nil {
		writeCaptureError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, capture)
}

func (a *API) handleCaptureStart(w http.ResponseWriter, r *http.Request) {
	var req captureStartRequest
	if err := readJSONRequest(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	names := dedupeStrings(req.Sandboxes)
	if len(names) == 0 {
		writeJSONError(w, http.StatusBadRequest, "select at least one sandbox")
		return
	}

	iface := strings.TrimSpace(req.Interface)
	if iface == "" {
		iface = "any"
	}
	filter := strings.TrimSpace(req.Filter)
	if err := validateCaptureFilter(filter); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateCaptureInterface(iface); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Snaplen < 0 || req.Snaplen > 262144 {
		writeJSONError(w, http.StatusBadRequest, "snaplen must be between 0 and 262144")
		return
	}

	options := CaptureOptions{Filter: filter, Interface: iface, Snaplen: req.Snaplen}
	captures := make([]Capture, 0, len(names))
	var errs []string
	for _, name := range names {
		capture, err := a.captureManager().Start(r.Context(), name, options)
		if capture != nil {
			captures = append(captures, *capture)
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", name, err))
		}
	}

	status := http.StatusOK
	if len(captures) == 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, capturesResponse{GeneratedAt: a.now(), Captures: captures, Errors: errs})
}

func (a *API) handleCaptureStop(w http.ResponseWriter, r *http.Request) {
	var req captureStopRequest
	if err := readJSONRequest(w, r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	all, err := a.captureManager().List()
	if err != nil {
		writeCaptureError(w, err)
		return
	}
	wanted := make(map[string]bool)
	for _, capture := range all {
		match := req.All
		for _, name := range req.Sandboxes {
			if strings.TrimSpace(name) == capture.Sandbox {
				match = true
			}
		}
		if match {
			wanted[capture.ID] = true
		}
	}
	for _, id := range req.IDs {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		writeJSONError(w, http.StatusBadRequest, "no captures matched")
		return
	}

	ids := make([]string, 0, len(wanted))
	for id := range wanted {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	captures := make([]Capture, 0, len(ids))
	var errs []string
	for _, id := range ids {
		capture, err := a.captureManager().Stop(r.Context(), id)
		if capture != nil {
			captures = append(captures, *capture)
		}
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", id, err))
		}
	}

	status := http.StatusOK
	if len(captures) == 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, capturesResponse{GeneratedAt: a.now(), Captures: captures, Errors: errs})
}

func (a *API) handleCapturePcap(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path, err := a.captureManager().PcapPath(id)
	if err != nil {
		writeCaptureError(w, err)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "capture file is not available")
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to stat capture file")
		return
	}

	w.Header().Set("Content-Type", "application/vnd.tcpdump.pcap")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{
		"filename": id + ".pcap",
	}))
	http.ServeContent(w, r, id+".pcap", stat.ModTime(), file)
}

func (a *API) handleCapturePackets(w http.ResponseWriter, r *http.Request) {
	limit := queryInt(r, "limit", 500)
	filter := strings.TrimSpace(r.URL.Query().Get("filter"))
	packets, err := a.captureManager().Packets(r.PathValue("id"), limit, filter)
	if err != nil {
		writeCaptureError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, packets)
}

func (a *API) handleCapturePacketDetail(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number < 1 {
		writeJSONError(w, http.StatusBadRequest, "packet number must be 1 or greater")
		return
	}
	detail, err := a.captureManager().Packet(r.PathValue("id"), number)
	if err != nil {
		writeCaptureError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (a *API) handleCaptureDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := a.captureManager().Delete(r.Context(), id); err != nil {
		writeCaptureError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

// readJSONRequest decodes a small JSON request body. Requiring
// application/json also prevents a cross-site form from triggering capture
// start/stop against a tokenless loopback server without a CORS preflight.
func readJSONRequest(w http.ResponseWriter, r *http.Request, dst any) error {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("Content-Type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func writeCaptureError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrCaptureNotFound), errors.Is(err, ErrCaptureNoPcap), errors.Is(err, ErrPacketNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, ErrCaptureRunning):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeJSONError(w, http.StatusGatewayTimeout, err.Error())
	default:
		writeJSONError(w, http.StatusBadRequest, err.Error())
	}
}

// filterFromRequest builds a Filter from query parameters. sandbox,
// direction, kind and verdict accept repeated or comma-separated values.
// Host verdicts are accepted on event filters too (to filter host events).
func filterFromRequest(r *http.Request, withVerdicts bool) Filter {
	q := r.URL.Query()
	filter := Filter{
		Sandboxes:  valueSet(queryValues(q, "sandbox")),
		Directions: directionSet(queryValues(q, "direction")),
		Kinds:      kindSet(queryValues(q, "kind")),
		Query:      strings.TrimSpace(q.Get("q")),
	}
	if withVerdicts {
		filter.Verdicts = verdictSet(queryValues(q, "verdict"))
	}
	return filter
}

func queryValues(q map[string][]string, key string) []string {
	var out []string
	for _, value := range q[key] {
		for _, part := range strings.Split(value, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

func valueSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

func directionSet(values []string) map[Direction]bool {
	if len(values) == 0 {
		return nil
	}
	set := make(map[Direction]bool, len(values))
	for _, value := range values {
		switch Direction(value) {
		case DirectionInbound, DirectionOutbound, DirectionListen, DirectionLoopback:
			set[Direction(value)] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func kindSet(values []string) map[Kind]bool {
	if len(values) == 0 {
		return nil
	}
	set := make(map[Kind]bool, len(values))
	for _, value := range values {
		set[Kind(value)] = true
	}
	return set
}

func verdictSet(values []string) map[Verdict]bool {
	if len(values) == 0 {
		return nil
	}
	set := make(map[Verdict]bool, len(values))
	for _, value := range values {
		switch Verdict(value) {
		case VerdictAllowed, VerdictBlocked:
			set[Verdict(value)] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func queryInt(r *http.Request, key string, fallback int) int {
	value := r.URL.Query().Get(key)
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return n
}

func queryUint(r *http.Request, key string, fallback uint64) uint64 {
	value := r.URL.Query().Get(key)
	if value == "" {
		return fallback
	}
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return fallback
	}
	return n
}

func queryUintHeader(r *http.Request, key string) uint64 {
	n, err := strconv.ParseUint(strings.TrimSpace(r.Header.Get(key)), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
