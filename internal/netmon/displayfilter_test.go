package netmon

import (
	"net"
	"testing"
)

func testFields() map[string][]fieldValue {
	return map[string][]fieldValue{
		"tcp":                 {{kind: fieldNumber, num: 1}},
		"ip":                  {{kind: fieldNumber, num: 1}},
		"tcp.port":            {{kind: fieldNumber, num: 443}, {kind: fieldNumber, num: 12345}},
		"tcp.srcport":         {{kind: fieldNumber, num: 12345}},
		"tcp.dstport":         {{kind: fieldNumber, num: 443}},
		"tcp.flags.syn":       {{kind: fieldNumber, num: 1}},
		"tcp.flags.ack":       {{kind: fieldNumber, num: 0}},
		"tcp.payload":         {{kind: fieldBytes, data: []byte("GET / HTTP/1.1\r\nHost: example.com\r\n")}},
		"ip.addr":             {{kind: fieldIP, ip: net.ParseIP("10.0.0.1")}, {kind: fieldIP, ip: net.ParseIP("10.0.0.2")}},
		"ip.src":              {{kind: fieldIP, ip: net.ParseIP("10.0.0.1")}},
		"ip.dst":              {{kind: fieldIP, ip: net.ParseIP("10.0.0.2")}},
		"ipv6.src":            {{kind: fieldIP, ip: net.ParseIP("2001:db8::1")}},
		"http":                {{kind: fieldNumber, num: 1}},
		"http.request.method": {{kind: fieldString, str: "GET"}},
		"http.host":           {{kind: fieldString, str: "example.com"}},
		"http.payload":        {{kind: fieldBytes, data: []byte("GET / HTTP/1.1\r\nHost: example.com\r\n")}},
		"dns.qry.name":        {{kind: fieldString, str: "Example.COM"}},
		"frame.len":           {{kind: fieldNumber, num: 54}},
		"data.data":           {{kind: fieldBytes, data: []byte("hello world")}},
	}
}

func TestDisplayFilterMatch(t *testing.T) {
	fields := testFields()
	tests := []struct {
		filter string
		want   bool
	}{
		{"", true},
		{"tcp", true},
		{"udp", false},
		{"not udp", true},
		{"tcp and ip", true},
		{"tcp and udp", false},
		{"tcp or udp", true},
		{"(tcp or udp) and ip", true},
		{"tcp.port == 443", true},
		{"tcp.port == 80", false},
		{"tcp.port != 80", true},
		{"tcp.port != 443", false},
		{"tcp.srcport == 12345", true},
		{"tcp.dstport == 443", true},
		{"tcp.flags.syn == 1", true},
		{"tcp.flags.ack == 1", false},
		{"tcp.flags.ack != 1", true},
		{"ip.addr == 10.0.0.1", true},
		{"ip.addr == 10.0.0.9", false},
		{"ip.addr != 10.0.0.9", true},
		{"ip.addr == 10.0.0.0/8", true},
		{"ip.src == 10.0.0.*", true},
		{"ip.addr == 10.0.0.*", true},
		{"ip.addr != 10.0.0.*", false},
		{"ip.addr == 172.17.0.*", false},
		{"ip.addr != 172.17.0.*", true},
		{"ip.addr != 172.17.0.0/24", true},
		{"ipv6.src == 2001:db8::*", true},
		{"ipv6.src == 2001:db9::*", false},
		{"ip.src == 10.0.0.1", true},
		{"ip.dst == 10.0.0.1", false},
		{"frame.len > 50", true},
		{"frame.len < 50", false},
		{"frame.len >= 54", true},
		{"frame.len <= 53", false},
		{`http.request.method == "GET"`, true},
		{`http.request.method == "POST"`, false},
		{`http.host contains "example"`, true},
		{`http.host contains "EXAMPLE"`, false},
		{`dns.qry.name contains "Example"`, true},
		{`dns.qry.name matches "(?i)example\\.com"`, true},
		{`tcp contains "GET"`, true},
		{`tcp contains "POST"`, false},
		{`http contains "Host: example.com"`, true},
		{`data.data contains "world"`, true},
		{"unknown.field == 1", false},
		{"tcp.port eq 443", true},
		{"tcp.port ne 443", false},
	}
	for _, tt := range tests {
		filter, err := ParseDisplayFilter(tt.filter)
		if err != nil {
			t.Errorf("ParseDisplayFilter(%q): %v", tt.filter, err)
			continue
		}
		if got := filter.Match(fields); got != tt.want {
			t.Errorf("filter %q = %v, want %v", tt.filter, got, tt.want)
		}
	}
}

func TestDisplayFilterErrors(t *testing.T) {
	for _, expr := range []string{
		"tcp.port ==",
		"tcp.port 443",
		"(tcp.port == 443",
		"tcp.port == 443)",
		"tcp.port ~ 443",
		`tcp.port matches "["`,
		`http.host == "unterminated`,
		"and tcp",
	} {
		if _, err := ParseDisplayFilter(expr); err == nil {
			t.Errorf("ParseDisplayFilter(%q) succeeded, want error", expr)
		}
	}
}

func TestDisplayFilterString(t *testing.T) {
	filter, err := ParseDisplayFilter(" tcp.port == 443 ")
	if err != nil {
		t.Fatalf("ParseDisplayFilter: %v", err)
	}
	if got := filter.String(); got != "tcp.port == 443" {
		t.Errorf("String() = %q", got)
	}
}
