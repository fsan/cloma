package netmon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func seededStore() *Store {
	store := NewStore(100)
	now := time.Now()
	store.SetSandbox(SandboxStatus{Name: "cloma-demo", Status: "running", Agent: "claude"})
	store.SetPolicySupported("cloma-demo", true)
	store.SetFlows("cloma-demo", []Flow{
		{ID: "in", Sandbox: "cloma-demo", Direction: DirectionInbound, Protocol: "tcp",
			Local: Endpoint{Host: "192.168.0.10", Port: 3080}, Remote: Endpoint{Host: "192.168.0.1", Port: 50000},
			FirstSeen: now, LastSeen: now},
		{ID: "out", Sandbox: "cloma-demo", Direction: DirectionOutbound, Protocol: "tcp",
			Local: Endpoint{Host: "192.168.0.10", Port: 52134}, Remote: Endpoint{Host: "1.2.3.4", Port: 443},
			Host: "1.2.3.4", Service: "https", FirstSeen: now, LastSeen: now},
	})
	store.SetHosts("cloma-demo", []HostEntry{
		{Sandbox: "cloma-demo", Host: "api.anthropic.com", Verdict: VerdictAllowed, Count: 2},
	})
	return store
}

func TestAPIEndpoints(t *testing.T) {
	api := NewAPI(seededStore(), "test-version")
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	getJSON := func(path string, target any) *http.Response {
		t.Helper()
		resp, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			t.Fatalf("GET %s = %s: %s", path, resp.Status, body)
		}
		if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
			resp.Body.Close()
			t.Fatalf("decode %s: %v", path, err)
		}
		resp.Body.Close()
		return resp
	}

	var health healthResponse
	getJSON("/api/health", &health)
	if !health.OK || health.Version != "test-version" || health.Sandboxes != 1 {
		t.Errorf("health = %+v", health)
	}

	var sandboxes sandboxesResponse
	getJSON("/api/sandboxes", &sandboxes)
	if len(sandboxes.Sandboxes) != 1 || sandboxes.Sandboxes[0].Name != "cloma-demo" {
		t.Errorf("sandboxes = %+v", sandboxes)
	}

	var flows flowsResponse
	getJSON("/api/flows", &flows)
	if flows.Count != 2 {
		t.Errorf("flows = %+v", flows)
	}

	var outbound flowsResponse
	getJSON("/api/flows?direction=outbound", &outbound)
	if outbound.Count != 1 || outbound.Flows[0].ID != "out" {
		t.Errorf("outbound flows = %+v", outbound)
	}

	var hosts hostsResponse
	getJSON("/api/hosts?verdict=allowed", &hosts)
	if hosts.Count != 1 || hosts.Hosts[0].Host != "api.anthropic.com" {
		t.Errorf("hosts = %+v", hosts)
	}

	resp, err := http.Get(server.URL + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "cloma network inspector") {
		t.Fatalf("GET / = %s, body %q", resp.Status, body)
	}

	resp, err = http.Get(server.URL + "/app.js")
	if err != nil {
		t.Fatalf("GET /app.js: %v", err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /app.js = %s", resp.Status)
	}
}

func TestAPIUnknownEndpoint(t *testing.T) {
	api := NewAPI(seededStore(), "test")
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/nope")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", resp.StatusCode)
	}
}

func TestAPIAuth(t *testing.T) {
	api := NewAPI(seededStore(), "test")
	api.Token = "secret"
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	resp, err := http.Get(server.URL + "/api/health")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("without token = %d, want 401", resp.StatusCode)
	}

	// UI assets carry no data and must load before the page can send a token.
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		resp, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("public asset %s = %d, want 200", path, resp.StatusCode)
		}
	}

	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/health", nil)
	req.Header.Set("Authorization", "Bearer secret")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET with header: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("with bearer token = %d, want 200", resp.StatusCode)
	}

	resp, err = http.Get(server.URL + "/api/health?token=secret")
	if err != nil {
		t.Fatalf("GET with query token: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("with query token = %d, want 200", resp.StatusCode)
	}
}

func testPostJSON(t *testing.T, url string, body any) *http.Response {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	return resp
}

func TestAPICaptures(t *testing.T) {
	manager, _, _ := newTestCaptureManager(t, "running")
	api := NewAPI(seededStore(), "test")
	api.Captures = manager
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	// Start one capture.
	resp := testPostJSON(t, server.URL+"/api/captures/start", captureStartRequest{
		Sandboxes: []string{"cloma-demo"},
		Filter:    "tcp port 443",
	})
	var started capturesResponse
	if err := json.NewDecoder(resp.Body).Decode(&started); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(started.Captures) != 1 {
		t.Fatalf("start = %s, %+v", resp.Status, started)
	}
	capture := started.Captures[0]
	if capture.Status != CaptureRunning || capture.Filter != "tcp port 443" {
		t.Fatalf("capture = %+v", capture)
	}

	// List/get.
	var list capturesResponse
	resp, err := http.Get(server.URL + "/api/captures")
	if err != nil {
		t.Fatalf("GET captures: %v", err)
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	resp.Body.Close()
	if len(list.Captures) != 1 {
		t.Fatalf("list = %+v", list)
	}

	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID)
	if err != nil {
		t.Fatalf("GET capture: %v", err)
	}
	var single Capture
	if err := json.NewDecoder(resp.Body).Decode(&single); err != nil {
		t.Fatalf("decode capture: %v", err)
	}
	resp.Body.Close()
	if single.ID != capture.ID || single.Status != CaptureRunning {
		t.Fatalf("single = %+v", single)
	}

	// A running capture refuses pcap and packet reads.
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/pcap")
	if err != nil {
		t.Fatalf("GET pcap: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("running pcap = %d, want 409", resp.StatusCode)
	}
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/packets")
	if err != nil {
		t.Fatalf("GET packets: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("running packets = %d, want 409", resp.StatusCode)
	}

	// Stop it.
	resp = testPostJSON(t, server.URL+"/api/captures/stop", captureStopRequest{IDs: []string{capture.ID}})
	var stopped capturesResponse
	if err := json.NewDecoder(resp.Body).Decode(&stopped); err != nil {
		t.Fatalf("decode stop: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(stopped.Captures) != 1 || stopped.Captures[0].Status != CaptureCompleted {
		t.Fatalf("stop = %s, %+v", resp.Status, stopped)
	}
	if stopped.Captures[0].Packets != 1 {
		t.Errorf("packets = %d, want 1", stopped.Captures[0].Packets)
	}

	// Download the pcap.
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/pcap")
	if err != nil {
		t.Fatalf("GET pcap: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pcap = %s: %s", resp.Status, body)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/vnd.tcpdump.pcap" {
		t.Errorf("content type = %q", got)
	}
	if !strings.Contains(resp.Header.Get("Content-Disposition"), capture.ID+".pcap") {
		t.Errorf("content disposition = %q", resp.Header.Get("Content-Disposition"))
	}
	if len(body) < 4 || body[0] != 0xd4 || body[1] != 0xc3 || body[2] != 0xb2 || body[3] != 0xa1 {
		t.Errorf("pcap body does not start with the magic: % x", body[:minInt(4, len(body))])
	}

	// Packet list.
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/packets?limit=10")
	if err != nil {
		t.Fatalf("GET packets: %v", err)
	}
	var packets CapturePackets
	if err := json.NewDecoder(resp.Body).Decode(&packets); err != nil {
		t.Fatalf("decode packets: %v", err)
	}
	resp.Body.Close()
	if len(packets.Packets) != 1 || packets.Total != 1 || packets.Packets[0].Protocol != "TCP" {
		t.Fatalf("packets = %+v", packets)
	}

	// Wireshark-style display filter.
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/packets?filter=" + url.QueryEscape("tcp.port == 443"))
	if err != nil {
		t.Fatalf("GET filtered packets: %v", err)
	}
	var filtered CapturePackets
	if err := json.NewDecoder(resp.Body).Decode(&filtered); err != nil {
		t.Fatalf("decode filtered packets: %v", err)
	}
	resp.Body.Close()
	if filtered.Matched != 1 || len(filtered.Packets) != 1 || filtered.Filter != "tcp.port == 443" {
		t.Fatalf("filtered packets = %+v", filtered)
	}

	// Invalid filter is a client error.
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/packets?filter=" + url.QueryEscape("tcp.port =="))
	if err != nil {
		t.Fatalf("GET bad filter: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad filter = %d, want 400", resp.StatusCode)
	}

	// Full packet detail.
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/packets/1")
	if err != nil {
		t.Fatalf("GET packet detail: %v", err)
	}
	var detail PacketDetail
	if err := json.NewDecoder(resp.Body).Decode(&detail); err != nil {
		t.Fatalf("decode packet detail: %v", err)
	}
	resp.Body.Close()
	if detail.Packet.Protocol != "TCP" || detail.Hex == "" || len(detail.Layers) == 0 {
		t.Fatalf("detail = %+v", detail)
	}
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID + "/packets/99")
	if err != nil {
		t.Fatalf("GET missing packet: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing packet = %d, want 404", resp.StatusCode)
	}

	// Delete.
	req, _ := http.NewRequest(http.MethodDelete, server.URL+"/api/captures/"+capture.ID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d", resp.StatusCode)
	}
	resp, err = http.Get(server.URL + "/api/captures/" + capture.ID)
	if err != nil {
		t.Fatalf("GET deleted: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted = %d, want 404", resp.StatusCode)
	}
}

func TestAPICaptureValidation(t *testing.T) {
	manager, calls, _ := newTestCaptureManager(t, "running")
	api := NewAPI(seededStore(), "test")
	api.Captures = manager
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	// Missing sandboxes.
	resp := testPostJSON(t, server.URL+"/api/captures/start", captureStartRequest{})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty start = %d, want 400", resp.StatusCode)
	}

	// Unknown sandbox: no capture is started, and the error is reported.
	resp = testPostJSON(t, server.URL+"/api/captures/start", captureStartRequest{Sandboxes: []string{"missing"}})
	var result capturesResponse
	_ = json.NewDecoder(resp.Body).Decode(&result)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest || len(result.Errors) == 0 {
		t.Errorf("missing start = %d, %+v", resp.StatusCode, result)
	}

	// Invalid filter is rejected before any exec.
	resp = testPostJSON(t, server.URL+"/api/captures/start", captureStartRequest{
		Sandboxes: []string{"cloma-demo"},
		Filter:    "tcp\nport 1",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad filter = %d, want 400", resp.StatusCode)
	}
	if len(*calls) != 0 {
		t.Errorf("exec called for validation failure: %+v", *calls)
	}

	// Wrong content type is rejected.
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/api/captures/start", strings.NewReader(`{"sandboxes":["cloma-demo"]}`))
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("text/plain start = %d, want 400", resp.StatusCode)
	}

	// Unknown JSON fields are rejected.
	resp = testPostJSON(t, server.URL+"/api/captures/start", map[string]any{
		"sandboxes": []string{"cloma-demo"},
		"bogus":     true,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown field = %d, want 400", resp.StatusCode)
	}
}

func TestAPIStream(t *testing.T) {
	store := seededStore()
	now := time.Now()
	flow := Flow{
		ID: "live", Sandbox: "cloma-demo", Direction: DirectionOutbound, Protocol: "tcp",
		Local: Endpoint{Host: "192.168.0.10", Port: 52135}, Remote: Endpoint{Host: "1.2.3.4", Port: 443},
		FirstSeen: now, LastSeen: now,
	}
	store.AddEvents(Event{Kind: KindOpen, Sandbox: "cloma-demo", Flow: &flow, Time: now})

	api := NewAPI(store, "test")
	server := httptest.NewServer(api.Handler())
	defer server.Close()

	// An explicit since=0 replays retained events, which is what
	// `cloma net watch --api` uses to start with the current state.
	req, _ := http.NewRequest(http.MethodGet, server.URL+"/api/stream?direction=outbound&since=0", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()

	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}

	reader := bufio.NewReader(resp.Body)
	readBlock := func() string {
		t.Helper()
		var lines []string
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatalf("read stream: %v (got %q)", err, strings.Join(lines, "\n"))
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" && len(lines) > 0 {
				return strings.Join(lines, "\n")
			}
			if line != "" {
				lines = append(lines, line)
			}
		}
	}

	hello := readBlock()
	if !strings.Contains(hello, "event: hello") || !strings.Contains(hello, `"sandboxes"`) {
		t.Fatalf("first block = %q, want hello", hello)
	}

	event := readBlock()
	if !strings.Contains(event, "event: flow.open") || !strings.Contains(event, "id: 1") {
		t.Fatalf("second block = %q, want flow.open id 1", event)
	}
	if !strings.Contains(event, `"direction":"outbound"`) {
		t.Fatalf("event block = %q, missing flow direction", event)
	}
}
