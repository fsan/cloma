package netmon

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
