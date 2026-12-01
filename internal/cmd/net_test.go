package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/fsan/cloma/internal/netmon"
)

func sampleFlow() netmon.Flow {
	return netmon.Flow{
		ID:        "tcp|1",
		Sandbox:   "cloma-demo",
		Direction: netmon.DirectionOutbound,
		Protocol:  "tcp",
		State:     "ESTABLISHED",
		Local:     netmon.Endpoint{Host: "192.168.0.10", Port: 52134},
		Remote:    netmon.Endpoint{Host: "1.2.3.4", Port: 443},
		Process:   "node",
		PID:       42,
		Service:   "https",
		BytesSent: 1200,
		BytesRecv: 3400,
	}
}

func TestFormatNetEventFlow(t *testing.T) {
	flow := sampleFlow()
	event := netmon.Event{
		Seq:     7,
		Time:    time.Date(2026, 12, 1, 10, 0, 0, 0, time.Local),
		Kind:    netmon.KindOpen,
		Sandbox: "cloma-demo",
		Flow:    &flow,
	}

	line := formatNetEvent(event, false)
	for _, want := range []string{
		"10:00:00", "cloma-demo", "OUT", "tcp",
		"192.168.0.10:52134", "->", "1.2.3.4:443",
		"node(42)", "https", "↑1.2kB", "↓3.4kB",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("line %q missing %q", line, want)
		}
	}
	if strings.Contains(line, "\x1b[") {
		t.Errorf("line %q should not contain ANSI codes when color is disabled", line)
	}
}

func TestFormatNetEventInboundUsesPeerFirst(t *testing.T) {
	flow := sampleFlow()
	flow.Direction = netmon.DirectionInbound
	flow.Local = netmon.Endpoint{Host: "192.168.0.10", Port: 3080}
	flow.Remote = netmon.Endpoint{Host: "192.168.0.1", Port: 50000}
	flow.Process = "node"
	flow.Service = "dsh"

	line := formatNetEvent(netmon.Event{Kind: netmon.KindAccept, Flow: &flow}, false)
	if !strings.Contains(line, "IN") {
		t.Errorf("line %q missing IN", line)
	}
	from := strings.Index(line, "192.168.0.1:50000")
	to := strings.Index(line, "192.168.0.10:3080")
	if from < 0 || to < 0 || from > to {
		t.Errorf("inbound line should show peer first: %q", line)
	}
}

func TestFormatNetEventHostAnnotation(t *testing.T) {
	flow := sampleFlow()
	flow.Remote = netmon.Endpoint{Host: "192.168.0.1", Port: 11434}
	flow.Host = "host.docker.internal"
	flow.Service = "ollama"

	line := formatNetEvent(netmon.Event{Kind: netmon.KindOpen, Flow: &flow}, false)
	if !strings.Contains(line, "host.docker.internal:11434") {
		t.Errorf("line %q missing annotated host", line)
	}
}

func TestFormatNetEventClose(t *testing.T) {
	flow := sampleFlow()
	line := formatNetEvent(netmon.Event{Kind: netmon.KindClose, Flow: &flow}, false)
	if !strings.Contains(line, "CLOSE") || !strings.Contains(line, "closed") {
		t.Errorf("close line %q missing CLOSE/closed", line)
	}
	if !strings.Contains(line, "↑1.2kB") || !strings.Contains(line, "↓3.4kB") {
		t.Errorf("close line %q missing byte totals", line)
	}
}

func TestFormatNetEventHostVerdicts(t *testing.T) {
	allowed := netmon.HostEntry{
		Sandbox: "cloma-demo", Host: "api.anthropic.com", Verdict: netmon.VerdictAllowed,
		ProxyType: "forward", Rule: "domain-allowed", Count: 9, Delta: 3,
	}
	line := formatNetEvent(netmon.Event{Kind: netmon.KindHostAllowed, Host: &allowed}, false)
	for _, want := range []string{"api.anthropic.com", "ALLOW", "forward", "×3", "(9 total)", "rule=domain-allowed"} {
		if !strings.Contains(line, want) {
			t.Errorf("allowed line %q missing %q", line, want)
		}
	}

	blocked := allowed
	blocked.Verdict = netmon.VerdictBlocked
	blocked.Reason = "domain-blocked"
	line = formatNetEvent(netmon.Event{Kind: netmon.KindHostBlocked, Host: &blocked}, false)
	if !strings.Contains(line, "BLOCK") || !strings.Contains(line, "domain-blocked") {
		t.Errorf("blocked line = %q", line)
	}
}

func TestFormatNetEventColor(t *testing.T) {
	flow := sampleFlow()
	line := formatNetEvent(netmon.Event{Kind: netmon.KindOpen, Flow: &flow}, true)
	if !strings.Contains(line, "\x1b[") || !strings.Contains(line, ansiOut) {
		t.Errorf("colored line = %q", line)
	}
}

func TestFormatNetEventMessages(t *testing.T) {
	line := formatNetEvent(netmon.Event{Kind: netmon.KindError, Sandbox: "cloma-demo", Message: "boom"}, false)
	if !strings.Contains(line, "ERROR") || !strings.Contains(line, "boom") {
		t.Errorf("error line = %q", line)
	}
	line = formatNetEvent(netmon.Event{Kind: netmon.KindSnapshot, Message: "2 connection(s)"}, false)
	if !strings.Contains(line, "SNAP") || !strings.Contains(line, "2 connection(s)") {
		t.Errorf("snapshot line = %q", line)
	}
}

func TestValidateListenAddress(t *testing.T) {
	tests := []struct {
		addr    string
		token   string
		wantErr bool
	}{
		{"127.0.0.1:8787", "", false},
		{"localhost:8787", "", false},
		{"[::1]:8787", "", false},
		{":8787", "", true},
		{"0.0.0.0:8787", "", true},
		{"192.168.1.5:8787", "", true},
		{"0.0.0.0:8787", "secret", false},
		{"not-an-address", "", true},
	}
	for _, tt := range tests {
		err := validateListenAddress(tt.addr, tt.token)
		if (err != nil) != tt.wantErr {
			t.Errorf("validateListenAddress(%q, %q) error = %v, wantErr %v", tt.addr, tt.token, err, tt.wantErr)
		}
	}
}

func TestDisplayAddress(t *testing.T) {
	tests := map[string]string{
		"127.0.0.1:8787": "127.0.0.1:8787",
		":8787":          "127.0.0.1:8787",
		"0.0.0.0:9000":   "127.0.0.1:9000",
		"[::1]:8787":     "[::1]:8787",
	}
	for addr, want := range tests {
		if got := displayAddress(addr); got != want {
			t.Errorf("displayAddress(%q) = %q, want %q", addr, got, want)
		}
	}
}

func TestSelectSandboxes(t *testing.T) {
	statuses := []netmon.SandboxStatus{
		{Name: "cloma-a", Status: "running"},
		{Name: "cloma-b", Status: "stopped"},
		{Name: "other", Status: "running"},
	}

	if got := selectSandboxes(statuses, nil); len(got) != 2 || got[0] != "cloma-a" || got[1] != "cloma-b" {
		t.Errorf("default scope = %v", got)
	}
	if got := selectSandboxes(statuses, []string{"other"}); len(got) != 1 || got[0] != "other" {
		t.Errorf("explicit scope = %v", got)
	}
	if got := selectSandboxes(statuses, []string{"missing"}); len(got) != 0 {
		t.Errorf("missing scope = %v", got)
	}
}

func TestParseDirectionFlag(t *testing.T) {
	for _, value := range []string{"", "inbound", "outbound", "listen", "loopback", "OUTBOUND"} {
		if _, err := parseDirectionFlag(value); err != nil {
			t.Errorf("parseDirectionFlag(%q) = %v", value, err)
		}
	}
	if _, err := parseDirectionFlag("sideways"); err == nil {
		t.Errorf("parseDirectionFlag(sideways) should fail")
	}
}

func TestConsumeSSE(t *testing.T) {
	stream := `event: hello
data: {"sandboxes":[]}

id: 1
event: flow.open
data: {"seq":1,"kind":"flow.open","sandbox":"cloma-demo","flow":{"sandbox":"cloma-demo","direction":"outbound","protocol":"tcp","local":{"host":"192.168.0.10","port":52134},"remote":{"host":"1.2.3.4","port":443}}}

: heartbeat

`
	var out bytes.Buffer
	printer := &eventPrinter{out: &out, json: false, color: false}
	if err := consumeSSE(strings.NewReader(stream), printer); err != nil {
		t.Fatalf("consumeSSE: %v", err)
	}

	got := out.String()
	if strings.Contains(got, "hello") {
		t.Errorf("hello event should not be printed: %q", got)
	}
	if !strings.Contains(got, "cloma-demo") || !strings.Contains(got, "192.168.0.10:52134") {
		t.Errorf("stream output = %q", got)
	}
	if printer.lastSeq != 1 {
		t.Errorf("lastSeq = %d, want 1", printer.lastSeq)
	}
}

func TestConsumeSSEJSON(t *testing.T) {
	stream := "id: 2\nevent: flow.close\ndata: {\"seq\":2,\"kind\":\"flow.close\",\"sandbox\":\"cloma-demo\"}\n\n"
	var out bytes.Buffer
	printer := &eventPrinter{out: &out, json: true}
	if err := consumeSSE(strings.NewReader(stream), printer); err != nil {
		t.Fatalf("consumeSSE: %v", err)
	}

	var event netmon.Event
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &event); err != nil {
		t.Fatalf("output is not JSON: %v (%q)", err, out.String())
	}
	if event.Kind != netmon.KindClose || event.Seq != 2 {
		t.Errorf("event = %+v", event)
	}
}
