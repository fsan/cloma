package netmon

import "testing"

const procSample = `#SOURCE proc
#PROC tcp
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0A00A8C0:9C40 0100A8C0:01BB 01 00000000:00000000 00:00000000 00000000  1000        0 22222 1 0000000000000000 20 4 30 10 -1
   1: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 11111 1 0000000000000000 100 0 0 10 0
#PROC tcp6
  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000000000000000000001000000:0C08 00000000000000000000000001000000:9C40 01 00000000:00000000 00:00000000 00000000  1000        0 33333 1 0000000000000000 20 4 30 10 -1
#PROC udp
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:0044 00000000:0000 07 00000000:00000000 00:00000000 00000000  0        0 44444 2 0000000000000000 0 0 0 0 0
#PROCS
22222	200	node
11111	123	sshd
33333	200	node
#ROUTE
Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0100A8C0	0003	0	0	0	00000000	0	0	0
`

func TestParseProcSnapshot(t *testing.T) {
	snapshot, err := parseProcSnapshot([]byte(procSample))
	if err != nil {
		t.Fatalf("parseProcSnapshot: %v", err)
	}
	if snapshot.Source != "proc" {
		t.Errorf("source = %q, want proc", snapshot.Source)
	}
	if snapshot.Gateway != "192.168.0.1" {
		t.Errorf("gateway = %q, want 192.168.0.1", snapshot.Gateway)
	}
	if len(snapshot.Sockets) != 4 {
		t.Fatalf("got %d sockets, want 4: %+v", len(snapshot.Sockets), snapshot.Sockets)
	}

	outbound := snapshot.Sockets[0]
	if outbound.Local.String() != "192.168.0.10:40000" {
		t.Errorf("local = %s, want 192.168.0.10:40000", outbound.Local)
	}
	if outbound.Remote.String() != "192.168.0.1:443" {
		t.Errorf("remote = %s, want 192.168.0.1:443", outbound.Remote)
	}
	if outbound.State != "ESTABLISHED" {
		t.Errorf("state = %q, want ESTABLISHED", outbound.State)
	}
	if outbound.Process != "node" || outbound.PID != 200 {
		t.Errorf("process = %q pid=%d, want node/200", outbound.Process, outbound.PID)
	}
	if outbound.UID != 1000 {
		t.Errorf("uid = %d, want 1000", outbound.UID)
	}

	listen := snapshot.Sockets[1]
	if listen.State != "LISTEN" || listen.Local.Port != 8080 {
		t.Errorf("listen = %+v, want LISTEN 8080", listen)
	}

	v6 := snapshot.Sockets[2]
	if v6.Local.Host != "::1" || v6.Local.Port != 3080 {
		t.Errorf("ipv6 local = %s, want [::1]:3080", v6.Local)
	}
	if v6.Remote.Host != "::1" || v6.Remote.Port != 40000 {
		t.Errorf("ipv6 remote = %s, want [::1]:40000", v6.Remote)
	}

	udp := snapshot.Sockets[3]
	if udp.Protocol != "udp" || udp.State != "UNCONN" || udp.Local.Port != 68 {
		t.Errorf("udp = %+v, want udp UNCONN :68", udp)
	}
}

func TestDecodeProcEndpoint(t *testing.T) {
	tests := []struct {
		addr string
		ipv6 bool
		want string
		port int
	}{
		{"0100007F:1F90", false, "127.0.0.1", 8080},
		{"00000000:0000", false, "0.0.0.0", 0},
		{"00000000000000000000000001000000:0C08", true, "::1", 3080},
	}
	for _, tt := range tests {
		got, ok := decodeProcEndpoint(tt.addr, tt.ipv6)
		if !ok {
			t.Errorf("decodeProcEndpoint(%q) not ok", tt.addr)
			continue
		}
		if got.Host != tt.want || got.Port != tt.port {
			t.Errorf("decodeProcEndpoint(%q) = %+v, want %s:%d", tt.addr, got, tt.want, tt.port)
		}
	}
}

func TestParseGatewayFromRoute(t *testing.T) {
	if got := gatewayFromRouteLine("default via 192.168.64.1 dev eth0 proto dhcp"); got != "192.168.64.1" {
		t.Errorf("gatewayFromRouteLine = %q", got)
	}
	if got := gatewayFromRouteLine("default dev eth0"); got != "" {
		t.Errorf("gatewayFromRouteLine without via = %q, want empty", got)
	}
	if got := gatewayFromProcRoute([]string{
		"Iface Destination Gateway Flags",
		"eth0 00000000 0100A8C0 0003",
	}); got != "192.168.0.1" {
		t.Errorf("gatewayFromProcRoute = %q, want 192.168.0.1", got)
	}
}
