package netmon

import "testing"

const ssSample = `tcp    LISTEN 0      4096                    0.0.0.0:22               0.0.0.0:*      users:(("sshd",pid=123,fd=3)) uid:0 ino:111 sk:1
tcp    ESTAB  0      0            192.168.64.2:52134              1.2.3.4:443    users:(("node",pid=200,fd=20)) uid:1000 ino:222 sk:2
	 cubic wscale:7,7 rto:204 rtt:0.5/0.2 ato:40 mss:32768 bytes_sent:1234 bytes_received:5678 segs_out:9
tcp    ESTAB  0      0                 [::1]:3080                 [::1]:43210  users:(("node",pid=200,fd=21)) uid:1000 ino:333 sk:3
udp    UNCONN 0      0                   0.0.0.0:68                    0.0.0.0:* users:(("dhclient",pid=88,fd=6)) uid:0 ino:444 sk:4
tcp    ESTAB  0      0                     ::1:19000                   ::1:53100 users:(("relay",pid=9,fd=1)) uid:0 ino:555 sk:5
`

func TestParseSSOutput(t *testing.T) {
	sockets, err := parseSSOutput([]byte(ssSample))
	if err != nil {
		t.Fatalf("parseSSOutput: %v", err)
	}
	if len(sockets) != 5 {
		t.Fatalf("got %d sockets, want 5: %+v", len(sockets), sockets)
	}

	listen := sockets[0]
	if listen.Protocol != "tcp" || listen.State != "LISTEN" {
		t.Errorf("listen socket = %+v, want tcp LISTEN", listen)
	}
	if listen.Local.Host != "0.0.0.0" || listen.Local.Port != 22 {
		t.Errorf("listen local = %+v, want 0.0.0.0:22", listen.Local)
	}
	if listen.Process != "sshd" || listen.PID != 123 || listen.Inode != "111" || listen.UID != 0 {
		t.Errorf("listen process fields = %+v", listen)
	}

	outbound := sockets[1]
	if outbound.Local.String() != "192.168.64.2:52134" || outbound.Remote.String() != "1.2.3.4:443" {
		t.Errorf("outbound endpoints = %s -> %s", outbound.Local, outbound.Remote)
	}
	if outbound.BytesSent != 1234 || outbound.BytesRecv != 5678 {
		t.Errorf("bytes = %d/%d, want 1234/5678", outbound.BytesSent, outbound.BytesRecv)
	}
	if outbound.Family() != "ipv4" {
		t.Errorf("family = %q, want ipv4", outbound.Family())
	}

	v6 := sockets[2]
	if v6.Local.Host != "::1" || v6.Local.Port != 3080 || v6.Remote.Host != "::1" {
		t.Errorf("ipv6 endpoints = %+v -> %+v", v6.Local, v6.Remote)
	}
	if v6.Family() != "ipv6" {
		t.Errorf("family = %q, want ipv6", v6.Family())
	}

	udp := sockets[3]
	if udp.Protocol != "udp" || udp.State != "UNCONN" || udp.Local.Port != 68 {
		t.Errorf("udp socket = %+v", udp)
	}

	// Unbracketed IPv6: the port is after the last colon.
	unbracketed := sockets[4]
	if unbracketed.Local.Host != "::1" || unbracketed.Local.Port != 19000 {
		t.Errorf("unbracketed ipv6 local = %+v, want ::1:19000", unbracketed.Local)
	}
	if unbracketed.Remote.Host != "::1" || unbracketed.Remote.Port != 53100 {
		t.Errorf("unbracketed ipv6 remote = %+v, want ::1:53100", unbracketed.Remote)
	}
}

func TestParseSSEndpoint(t *testing.T) {
	tests := []struct {
		in   string
		host string
		port int
		ok   bool
	}{
		{"127.0.0.1:22", "127.0.0.1", 22, true},
		{"*:443", "", 443, true},
		{"[::]:80", "::", 80, true},
		{"[fe80::1%eth0]:53", "fe80::1", 53, true},
		{"192.168.1.2:0", "192.168.1.2", 0, true},
		{"", "", 0, false},
		{"nope", "", 0, false},
	}
	for _, tt := range tests {
		got, ok := parseSSEndpoint(tt.in)
		if ok != tt.ok {
			t.Errorf("parseSSEndpoint(%q) ok = %v, want %v", tt.in, ok, tt.ok)
			continue
		}
		if !ok {
			continue
		}
		if got.Host != tt.host || got.Port != tt.port {
			t.Errorf("parseSSEndpoint(%q) = %+v, want %s:%d", tt.in, got, tt.host, tt.port)
		}
	}
}

func TestParseSSOutputToleratesHeader(t *testing.T) {
	sockets, err := parseSSOutput([]byte("Netid State Recv-Q Send-Q Local Address:Port Peer Address:Port Process\n"))
	if err != nil {
		t.Fatalf("parseSSOutput: %v", err)
	}
	if len(sockets) != 0 {
		t.Fatalf("header produced %d sockets", len(sockets))
	}
}
